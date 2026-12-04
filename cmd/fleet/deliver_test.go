package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
)

// deliverRig points fleet deliver at a temp fleet home, a temp html_dir and
// recorder scripts in place of the clipboard and the opener, so no test
// touches the real clipboard, browser, ~/Downloads or ~/.fleet.
type deliverRig struct {
	home, htmlDir, rec string
	out                *bytes.Buffer
}

func newDeliverRig(t *testing.T, openerExit int) *deliverRig {
	t.Helper()
	d := t.TempDir()
	r := &deliverRig{home: filepath.Join(d, "home"), htmlDir: filepath.Join(d, "Downloads"), rec: filepath.Join(d, "rec"), out: &bytes.Buffer{}}
	for _, p := range []string{r.home, r.htmlDir, r.rec} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	clip := filepath.Join(d, "clip.sh")
	open := filepath.Join(d, "open.sh")
	dwrite(t, clip, "#!/bin/sh\nprintf '%s\\n' \"$@\" > "+r.rec+"/clip.args\ncat > "+r.rec+"/clip.in\n")
	dwrite(t, open, "#!/bin/sh\nprintf '%s\\n' \"$@\" >> "+r.rec+"/open.args\nexit "+string(rune('0'+openerExit))+"\n")
	_ = os.Chmod(clip, 0o755)
	_ = os.Chmod(open, 0o755)
	cfg := filepath.Join(d, "config.toml")
	dwrite(t, cfg, "[ext.deliver]\nhtml_dir = \""+r.htmlDir+"\"\n")
	t.Setenv("FLEET_HOME", r.home)
	t.Setenv("FLEET_CONFIG", cfg)
	t.Setenv("FLEET_DELIVER_CLIP", clip)
	t.Setenv("FLEET_DELIVER_OPEN", open)
	t.Setenv("FLEET_AGENT", "a1")
	stdout, stdin := cliStdout, cliStdin
	t.Cleanup(func() { cliStdout, cliStdin = stdout, stdin })
	cliStdout = r.out
	return r
}

func dwrite(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *deliverRig) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.rec, name))
	return string(b)
}

func TestDeliverCopiesRich(t *testing.T) {
	r := newDeliverRig(t, 0)
	md := filepath.Join(t.TempDir(), "result.md")
	dwrite(t, md, "Status: **shipped**, see [the PR](https://example.com/pr/1).\n\n- tests pass\n- docs updated\n")
	if err := cmdDeliver([]string{"--copy", "--as", "teams", md}); err != nil {
		t.Fatal(err)
	}
	if args := r.read("clip.args"); strings.TrimSpace(args) != "text/html" {
		t.Errorf("clipboard offered %q, want text/html", args)
	}
	in := r.read("clip.in")
	for _, w := range []string{`<a href="https://example.com/pr/1">`, "<strong>shipped</strong>", "<li>tests pass</li>"} {
		if !strings.Contains(in, w) {
			t.Errorf("clipboard html lacks %q:\n%s", w, in)
		}
	}
	if got := r.out.String(); !strings.HasPrefix(got, "delivered: copied result.md to the clipboard as teams (") {
		t.Errorf("output = %q", got)
	}
	if r.read("open.args") != "" {
		t.Error("a copy opened something")
	}
	b, _ := os.ReadFile(filepath.Join(r.home, "deliveries.jsonl"))
	if !strings.Contains(string(b), `"who":"a1"`) || !strings.Contains(string(b), `"action":"copy"`) {
		t.Errorf("record = %s", b)
	}
}

func TestDeliverDefaultActionByKind(t *testing.T) {
	r := newDeliverRig(t, 0)
	dir := t.TempDir()
	md, pdf := filepath.Join(dir, "note.md"), filepath.Join(dir, "plan.pdf")
	dwrite(t, md, "# hi\n")
	dwrite(t, pdf, "%PDF-1.4\n")
	if err := cmdDeliver([]string{md}); err != nil {
		t.Fatal(err)
	}
	if r.read("clip.args") == "" || r.read("open.args") != "" {
		t.Errorf(".md: clip %q open %q, want copied only", r.read("clip.args"), r.read("open.args"))
	}
	if err := cmdDeliver([]string{pdf}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(r.read("open.args")); got != pdf {
		t.Errorf(".pdf opened %q, want %q in place", got, pdf)
	}
	if err := cmdDeliver([]string{"https://example.com/x"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(r.read("open.args")), "https://example.com/x") {
		t.Errorf("url not opened: %q", r.read("open.args"))
	}
}

func TestDeliverOpensHTMLFromDownloads(t *testing.T) {
	r := newDeliverRig(t, 0)
	src := filepath.Join(t.TempDir(), "report.html")
	dwrite(t, src, "<h1>report</h1>")
	for range 2 {
		if err := cmdDeliver([]string{src}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(r.htmlDir, "report.html"), filepath.Join(r.htmlDir, "report-1.html")}
	if got := strings.Fields(r.read("open.args")); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("opened %q, want %q", got, want)
	}
	for _, p := range want {
		if b, err := os.ReadFile(p); err != nil || string(b) != "<h1>report</h1>" {
			t.Errorf("%s = %q, %v", p, b, err)
		}
	}
}

func TestDeliverFailuresExitNonZero(t *testing.T) {
	newDeliverRig(t, 3)
	dir := t.TempDir()
	html, empty, big := filepath.Join(dir, "a.html"), filepath.Join(dir, "e.md"), filepath.Join(dir, "big.md")
	dwrite(t, html, "<p>x</p>")
	dwrite(t, empty, "")
	dwrite(t, big, strings.Repeat("x", 1<<20+1))
	for name, args := range map[string][]string{
		"failed opener": {html},
		"missing file":  {filepath.Join(dir, "nope.md")},
		"empty file":    {empty},
		"over 1 MB":     {"--copy", big},
		"dash junk":     {"--", "-rf"},
		"bad format":    {"--as", "docx", html},
	} {
		if err := cmdDeliver(args); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDeliverLastRedoesStdin(t *testing.T) {
	r := newDeliverRig(t, 0)
	cliStdin = strings.NewReader("**hello** from stdin\n")
	if err := cmdDeliver([]string{"-"}); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(r.rec, "clip.in"))
	cliStdin = strings.NewReader("")
	if err := cmdDeliver([]string{"--last"}); err != nil {
		t.Fatal(err)
	}
	if in := r.read("clip.in"); !strings.Contains(in, "<strong>hello</strong> from stdin") {
		t.Errorf("redo copied %q", in)
	}
	r.out.Reset()
	if err := cmdDeliver([]string{"--ls"}); err != nil {
		t.Fatal(err)
	}
	if got := r.out.String(); strings.Count(got, "stdin") != 2 || !strings.Contains(got, "a1") {
		t.Errorf("--ls = %q", got)
	}
}

func TestDeliverDaySection(t *testing.T) {
	r := newDeliverRig(t, 0)
	md := filepath.Join(t.TempDir(), "summary.md")
	dwrite(t, md, "done\n")
	if err := cmdDeliver([]string{md}); err != nil {
		t.Fatal(err)
	}
	cliStdin = strings.NewReader("later text")
	if err := cmdDeliver([]string{"--title", "standup", "-"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	got := deliverDay(context.Background(), recall.DayOpts{Home: r.home, Since: now.Add(-time.Hour), Now: now})
	if !strings.HasPrefix(got, "## Delivered\n") {
		t.Fatalf("day = %q", got)
	}
	i, j := strings.Index(got, "standup"), strings.Index(got, "summary.md")
	if i < 0 || j < 0 || i > j {
		t.Errorf("want both, newest first:\n%s", got)
	}
	if !strings.Contains(got, "--last 2") {
		t.Errorf("no redo hint:\n%s", got)
	}
	if deliverDay(context.Background(), recall.DayOpts{Home: r.home, Since: now.Add(time.Hour), Now: now}) != "" {
		t.Error("deliveries before the digest's start are listed")
	}
}

func TestDeliverLastRedoesURLOpen(t *testing.T) {
	r := newDeliverRig(t, 0)
	if err := cmdDeliver([]string{"https://example.com/x"}); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(r.rec, "open.args"))
	if err := cmdDeliver([]string{"--last"}); err != nil {
		t.Fatal(err)
	}
	if got := r.read("open.args"); got != "https://example.com/x\n" {
		t.Errorf("redo opened %q", got)
	}
}

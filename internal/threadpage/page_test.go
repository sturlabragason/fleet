package threadpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/testenv"
	"github.com/sturlabragason/fleet/internal/threads"
)

func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func testView() threads.View {
	return threads.View{Now: t0, Threads: []threads.Thread{
		{ID: "ask", Title: "Pick a logo", State: threads.Quiet, LastState: "question", Agents: []string{"a"}, Area: "web", Touched: t0.Add(-time.Hour),
			Links: []string{"https://pages.example/decide-logo/"}, Evidence: []threads.Evidence{{Kind: "report", At: t0.Add(-time.Hour), Text: "question: logo A or B?"}}},
		{ID: "run", Title: "Build it", State: threads.Active, Working: true, Live: "b", Touched: t0},
		{ID: "held", Title: "Later", State: threads.Paused, Touched: t0.Add(-time.Hour)},
		{ID: "old", Title: "Old work <b>", State: threads.Quiet, Agents: []string{"c"}, Stopped: "x", Area: "web", Touched: t0.Add(-5 * 24 * time.Hour)},
		{ID: "gone", Title: "Shipped", State: threads.Done, Touched: t0},
	}}
}

func TestRender(t *testing.T) {
	var b bytes.Buffer
	if err := Render(&b, testView(), map[string][]string{"old": {"https://pages.example/old-notes/"}}); err != nil {
		t.Fatal(err)
	}
	h := b.String()
	for _, want := range []string{
		"1 wait on you. 1 are running, 0 are open with nobody on them, and 1 have gone quiet.",
		`id="t-ask"`, `decide-logo ↗`, `old-notes ↗`, "Old work &lt;b&gt;", "This week: 1 done, 0 let go.",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(h, `id="t-gone"`) {
		t.Error("a done thread is on the page")
	}
	if n := strings.Count(h, `value="__ARTIFACT_SEND_TOKEN__"`); n != 1 {
		t.Errorf("send token %d times, want 1", n)
	}
	run := h[strings.Index(h, `id="t-run"`):]
	if run = run[:strings.Index(run, "</article>")]; strings.Contains(run, "data-act") {
		t.Error("a running thread offers actions")
	}
}

func TestSchema(t *testing.T) {
	var s struct {
		Decision string
		Items    []struct {
			Key  string
			Text int
		}
	}
	if err := json.Unmarshal(Schema(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Decision != decision || len(s.Items) != len(idFields)+1 || len(s.Items) > 16 {
		t.Fatalf("schema %+v", s)
	}
}

type calls struct{ got []string }

func (c *calls) seams(t *testing.T) {
	t.Helper()
	p, r, o, n := park, release, reopen, now
	t.Cleanup(func() { park, release, reopen, now = p, r, o, n })
	park = func(_ context.Context, _, id, next string) error {
		c.got = append(c.got, "pause "+id+": "+next)
		return nil
	}
	release = func(_ context.Context, _, id, why string) error {
		c.got = append(c.got, "letgo "+id+": "+why)
		return nil
	}
	reopen = func(_ context.Context, _, id string) error { c.got = append(c.got, "resume "+id); return nil }
	now = func() time.Time { return t0 }
}

func TestApply(t *testing.T) {
	cases := []struct {
		name    string
		answer  string
		want    []string
		dropped []string
	}{
		{"pause, let go and resume", `{"decision":"threads","text":{"pause":"ask","letgo2":"old","resume":"held","why":"done elsewhere"}}`,
			[]string{"pause ask: paused from the threads page", "resume held", "letgo old: done elsewhere"}, nil},
		{"default reason", `{"decision":"threads","text":{"letgo":"old"}}`, []string{"letgo old: let go from the threads page"}, nil},
		{"unknown, closed, running and repeated ids are dropped", `{"decision":"threads","text":{"letgo":"nope gone run old","letgo3":"old"}}`,
			[]string{"letgo old: let go from the threads page"}, []string{"nope", "gone", "run", "old"}},
		{"resume needs a paused thread", `{"decision":"threads","text":{"resume":"ask"}}`, nil, []string{"ask"}},
		{"another decision", `{"decision":"decide-x","text":{"letgo":"old"}}`, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var k calls
			k.seams(t)
			n, dropped := apply(t.Context(), "home", testView(), []byte(c.answer))
			if !slices.Equal(k.got, c.want) || n != len(c.want) || !slices.Equal(dropped, c.dropped) {
				t.Errorf("got %q (n=%d) dropped %q, want %q dropped %q", k.got, n, dropped, c.want, c.dropped)
			}
		})
	}
}

const pageLine = "ask-logos\tprivate\t2026-11-16T10:00:00Z\thttps://pages.example/ask-logos/\n"

func TestSyncPublishes(t *testing.T) {
	home := t.TempDir()
	var k calls
	k.seams(t)
	var answer, list string
	var published, ever int
	r0, s0 := runArtifact, snapshot
	t.Cleanup(func() { runArtifact, snapshot = r0, s0 })
	snapshot = func(context.Context, string, time.Time) (threads.View, error) { return testView(), nil }
	runArtifact = func(_ context.Context, args ...string) ([]byte, error) {
		switch args[0] {
		case "answer":
			if ever == 0 {
				t.Error("took an answer before the first publish")
			}
			if answer == "broken" {
				return nil, exitErr(t, 1)
			}
			if answer == "" {
				return nil, exitErr(t, noAnswer)
			}
			a := answer
			answer = ""
			return []byte(a), nil
		case "publish":
			if _, err := os.Stat(filepath.Join(args[2], "answer.json")); err != nil {
				t.Errorf("published without answer.json: %v", err)
			}
			published++
			ever++
			return []byte("https://pages.example/threads/\n"), nil
		case "list":
			return []byte(list), nil
		}
		return nil, nil
	}
	steps := []struct {
		name    string
		answer  string
		list    string
		at      time.Duration
		force   bool
		publish bool
	}{
		{"first publish", "", "", 0, false, true},
		{"same view, later", "", "", 10 * time.Minute, false, false},
		{"forced", "", "", 11 * time.Minute, true, true},
		{"a failed take still publishes", "broken", "", 11 * time.Minute, true, true},
		{"a send republishes at once", `{"decision":"threads","text":{"letgo":"old"}}`, "", 12 * time.Minute, false, true},
		{"a new page, too soon", "", pageLine, 14 * time.Minute, false, false},
		{"a new page republishes", "", pageLine, 17 * time.Minute, false, true},
	}
	for _, s := range steps {
		answer, list, published = s.answer, s.list, 0
		now = func() time.Time { return t0.Add(s.at) }
		r, err := Sync(t.Context(), home, testView(), s.force)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if r.Published != s.publish || published != map[bool]int{true: 1}[s.publish] {
			t.Errorf("%s: published %v (%d calls), want %v", s.name, r.Published, published, s.publish)
		}
		if r.URL != "https://pages.example/threads/" {
			t.Errorf("%s: url %q", s.name, r.URL)
		}
	}
	if !slices.Equal(k.got, []string{"letgo old: let go from the threads page"}) {
		t.Errorf("applied %q", k.got)
	}
}

// exitErr is a real *exec.ExitError with the given code.
func exitErr(t *testing.T, code int) error {
	t.Helper()
	err := exec.CommandContext(t.Context(), "sh", "-c", "exit "+strconv.Itoa(code)).Run()
	if ee := (*exec.ExitError)(nil); !errors.As(err, &ee) {
		t.Fatalf("no exit error: %v", err)
	}
	return err
}

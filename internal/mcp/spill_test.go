package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/sturlabragason/fleet/internal/supervisor"
)

// An admiral with only fleet tools reads all of a 24 KB saved reply through
// fleet_brief file=… pages, each under pageBytes, and can search it; files
// that are not saved replies under the temp dir are refused.
func TestBriefReadsSavedReply(t *testing.T) {
	s, _, _ := memServer(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	var want strings.Builder
	for i := 0; want.Len() < 24<<10; i++ {
		fmt.Fprintf(&want, "line-%04d %s\n", i, strings.Repeat("é", 40))
	}
	spill := filepath.Join(tmp, "1763-copilot-tool-output-abc.txt")
	if err := os.WriteFile(spill, []byte(want.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	var got strings.Builder
	for off, pages := 0, 0; ; pages++ {
		if pages > 10 {
			t.Fatal("paging does not end")
		}
		out, isErr := callText(t, s, "fleet_brief", map[string]any{"file": spill, "offset": off})
		head, body, _ := strings.Cut(out, "\n")
		if isErr || len(body) > pageBytes {
			t.Fatalf("page at %d: error=%v, %d bytes", off, isErr, len(body))
		}
		got.WriteString(body)
		if strings.HasSuffix(head, "; end") {
			break
		}
		if _, err := fmt.Sscanf(head[strings.Index(head, "offset=")+len("offset="):], "%d", &off); err != nil {
			t.Fatalf("no next offset in %q", head)
		}
	}
	if got.String() != want.String() {
		t.Error("pages do not add up to the file")
	}
	if out, _ := callText(t, s, "fleet_brief", map[string]any{"file": spill, "query": "LINE-0123"}); !strings.Contains(out, "1 lines match") || !strings.Contains(out, "124 (offset=") {
		t.Errorf("query:\n%s", out)
	}

	outside := filepath.Join(t.TempDir(), "x-copilot-tool-output-y.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o600)
	link := filepath.Join(tmp, "2-copilot-tool-output-link.txt")
	_ = os.Symlink(filepath.Join(s.F.Home, "pinned.log"), link)
	plain := filepath.Join(tmp, "notes.txt")
	_ = os.WriteFile(plain, []byte("secret"), 0o600)
	fifo := filepath.Join(tmp, "3-copilot-tool-output-fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{outside, link, plain, fifo, "relative-copilot-tool-output.txt", filepath.Join(tmp, "..", filepath.Base(outside))} {
		if out, isErr := callText(t, s, "fleet_brief", map[string]any{"file": f}); !isErr || strings.Contains(out, "secret") {
			t.Errorf("%s was not refused: %s", f, out)
		}
	}
}

// A fresh admiral reads the old one's carry-over under ~/.fleet/drafts
// (ADR-312), and nothing else there.
func TestBriefReadsCarryOver(t *testing.T) {
	s, _, _ := memServer(t)
	dir := supervisor.DraftsDir(s.F.Home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	carry := filepath.Join(dir, "main"+supervisor.UnansweredMark+"20261207-133003.md")
	typed := filepath.Join(dir, "main-20261207-133003.txt")
	_ = os.WriteFile(carry, []byte("user: deploy web-nav?\n"), 0o600)
	_ = os.WriteFile(typed, []byte("secret"), 0o600)
	if out, isErr := callText(t, s, "fleet_brief", map[string]any{"file": carry}); isErr || !strings.Contains(out, "deploy web-nav?") {
		t.Errorf("carry-over: error=%v %s", isErr, out)
	}
	if out, isErr := callText(t, s, "fleet_brief", map[string]any{"file": typed}); !isErr || strings.Contains(out, "secret") {
		t.Errorf("%s was not refused: %s", typed, out)
	}
}

// A temp-dir component swapped for a symlink after spillPath checked the
// path can't lead openSpill out of the temp dir.
func TestOpenSpillStaysInTempDir(t *testing.T) {
	tmp, outside := t.TempDir(), t.TempDir()
	name := "x-copilot-tool-output-y.txt"
	if err := os.WriteFile(filepath.Join(outside, name), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(tmp, "d")); err != nil {
		t.Fatal(err)
	}
	if f, _, err := openSpill(tmp, filepath.Join("d", name), name); err == nil {
		_ = f.Close()
		t.Fatal("opened a file outside the temp dir")
	}
}

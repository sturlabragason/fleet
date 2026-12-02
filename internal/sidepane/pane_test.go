package sidepane

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

// A side pane opens as a full-height column on the right edge, outside the
// wall's slots; it folds to a strip and back, toggles off into sp-<name> and
// back as the same pane, and close stops it (ADR-261).
func TestShowToggleClose(t *testing.T) {
	t.Setenv("FLEET_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int64()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	sup, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "300", "-y", "80", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	ov, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(sup, "@role", "sup")
	c.SetPaneOption(ov, "@role", "ov")
	// The fake fleet binary: `exe sidepane run board` just waits.
	exe := filepath.Join(t.TempDir(), "fleet")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := wall.New(c, "f")

	if _, err := Show(c, w, "f", exe, "board"); err != nil {
		t.Fatal(err)
	}
	p := only(t, c)
	if !p.Shown {
		t.Fatalf("not shown: %+v", p)
	}
	if geo := geometry(c, p.ID); geo != "main 0 299 80" {
		t.Errorf("window, top, right, height = %q, want \"main 0 299 80\" (right edge, full height)", geo)
	}
	if s, _ := w.Read(); len(s.Wall) != 0 || len(s.Side) != 1 {
		t.Errorf("wall %d side %d, want 0 and 1: a side pane is not a wall slot", len(s.Wall), len(s.Side))
	}
	if _, err := Do(c, w, "f", exe, "fold-toggle", ""); err != nil {
		t.Fatal(err)
	}
	if width, _ := c.Run("display-message", "-p", "-t", p.ID, "#{pane_width}"); width != "3" {
		t.Errorf("folded width %q, want 3", width)
	}
	if _, err := Do(c, w, "f", exe, "unfold", ""); err != nil {
		t.Fatal(err)
	}
	if width, _ := c.Run("display-message", "-p", "-t", p.ID, "#{pane_width}"); width != "90" {
		t.Errorf("unfolded width %q, want 90", width)
	}
	if msg, _ := Toggle(c, w, "f", exe, "board"); !strings.Contains(msg, "hidden") {
		t.Errorf("toggle = %q", msg)
	}
	if win, _ := c.Run("display-message", "-p", "-t", p.ID, "#{window_name}"); win != "sp-board" {
		t.Errorf("hidden in window %q, want sp-board", win)
	}
	if _, err := Show(c, w, "f", exe, "board"); err != nil {
		t.Fatal(err)
	}
	if again := only(t, c); again.ID != p.ID || !again.Shown {
		t.Errorf("reopen = %+v, want %s back in the column", again, p.ID)
	}
	// A pinned wall tile from before the column is moved into it.
	c.SetPaneOption(p.ID, "@role", "wall")
	c.SetPaneOption(p.ID, "@fleet_pin", "1")
	if legacy := only(t, c); !legacy.Shown {
		t.Errorf("pre-column tile = %+v, want shown", legacy)
	}
	if s, _ := w.Read(); len(s.Wall) != 0 || len(s.Side) != 1 {
		t.Errorf("after the move: wall %d side %d, want 0 and 1", len(s.Wall), len(s.Side))
	}
	if _, err := Close(c, w, "f", "board"); err != nil {
		t.Fatal(err)
	}
	if ps, _ := List(c, "f"); len(ps) != 0 {
		t.Errorf("after close: %+v", ps)
	}
	if _, err := Show(c, w, "f", exe, "rm -rf"); err == nil {
		t.Error("an unknown view opened")
	}
}

func geometry(c *tmux.Client, pane string) string {
	out, _ := c.Run("display-message", "-p", "-t", pane, "#{window_name} #{pane_top} #{pane_right} #{pane_height}")
	return strings.TrimSpace(out)
}

func only(t *testing.T, c *tmux.Client) Pane {
	t.Helper()
	ps, err := List(c, "f")
	if err != nil || len(ps) != 1 {
		t.Fatalf("side panes = %+v, %v; want one", ps, err)
	}
	return ps[0]
}

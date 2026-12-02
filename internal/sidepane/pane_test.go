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

// A side pane opens as a pinned wall tile, toggles off into sp-<name> and
// back as the same pane, and close stops it.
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
	if !p.OnWall {
		t.Fatalf("not on the wall: %+v", p)
	}
	if pin, _ := c.Run("display-message", "-p", "-t", p.ID, "#{@fleet_pin} #{window_name}"); pin != "1 main" {
		t.Errorf("pin and window = %q, want \"1 main\"", pin)
	}
	if msg, _ := Toggle(c, w, "f", exe, "board"); !strings.Contains(msg, "off the wall") {
		t.Errorf("toggle = %q", msg)
	}
	if win, _ := c.Run("display-message", "-p", "-t", p.ID, "#{window_name}"); win != "sp-board" {
		t.Errorf("hidden in window %q, want sp-board", win)
	}
	if _, err := Show(c, w, "f", exe, "board"); err != nil {
		t.Fatal(err)
	}
	if again := only(t, c); again.ID != p.ID || !again.OnWall {
		t.Errorf("reopen = %+v, want %s back on the wall", again, p.ID)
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

func only(t *testing.T, c *tmux.Client) Pane {
	t.Helper()
	ps, err := List(c, "f")
	if err != nil || len(ps) != 1 {
		t.Fatalf("side panes = %+v, %v; want one", ps, err)
	}
	return ps[0]
}

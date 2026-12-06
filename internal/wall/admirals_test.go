package wall

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/tmux"
)

// Admirals that do not fit the column are moved to sup-hidden by apply, and
// the visible ones keep their window.
func TestApplyHidesAdmiralsThatDoNotFit(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	// A short window: only one admiral fits the column.
	sup1, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "200", "-y", "12", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	c.SetPaneOption(sup1, "@role", "sup")
	sup2, _ := c.Run("split-window", "-d", "-v", "-t", sup1, "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(sup2, "@role", "sup")
	c.SetPaneOption(sup2, "@fleet_admiral", "print")
	ov, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ov, "@role", "ov")
	w := New(c, "f")
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	win := func(id string) string {
		out, _ := c.Run("display-message", "-p", "-t", id, "#{window_name}")
		return out
	}
	if win(sup1) != "main" || win(sup2) != "sup-hidden" {
		t.Fatalf("windows: main admiral %q, second %q", win(sup1), win(sup2))
	}
	// No room yet: the next apply must not pull it back only to hide it again.
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if win(sup2) != "sup-hidden" {
		t.Errorf("second admiral moved to %q with no room in the column", win(sup2))
	}
	// Room again: it comes back under main.
	c.Run("resize-window", "-t", "f:main", "-y", "80")
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if win(sup2) != "main" {
		t.Errorf("second admiral in %q after the window grew, want main", win(sup2))
	}
}

// setupTwoAdmirals is setupWall with a second admiral ("personal") stacked
// under the main one.
func setupTwoAdmirals(t *testing.T, n int) (*tmux.Client, *Wall, []string, string) {
	t.Helper()
	c, w, agents := setupWall(t, n)
	s, err := w.Read()
	if err != nil {
		t.Fatal(err)
	}
	sup2, err := c.Run("split-window", "-d", "-v", "-t", s.Sups[0], "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Fatal(err)
	}
	c.SetPaneOption(sup2, "@role", "sup")
	c.SetPaneOption(sup2, "@fleet_admiral", "personal")
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	return c, w, agents, sup2
}

func paneHeight(t *testing.T, c *tmux.Client, id string) int {
	t.Helper()
	out, _ := c.Run("display-message", "-p", "-t", id, "#{pane_height}")
	h, _ := strconv.Atoi(strings.TrimSpace(out))
	return h
}

// A second admiral the user shrank stays that size through every relayout:
// tile clicks, shows, presets and admiral hide/show (the "snaps back to 50%"
// bug).
func TestShrunkAdmiralKeepsItsSize(t *testing.T) {
	c, w, agents, sup2 := setupTwoAdmirals(t, 3)
	if h := paneHeight(t, c, sup2); h < 30 {
		t.Fatalf("second admiral starts at %d rows, want an even split", h)
	}
	c.Run("resize-pane", "-t", sup2, "-y", "3")
	if h := paneHeight(t, c, sup2); h != 3 {
		t.Skipf("tmux did not resize the pane (%d rows)", h)
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"cached apply", w.ApplyCached},
		{"apply", w.Apply},
		{"show", func() error { noTarget(t, w); _, err := w.Show(agents[0]); return err }},
		{"show 2", func() error { noTarget(t, w); _, err := w.Show(agents[1]); return err }},
		{"focus click", func() error { focusHook(t, c, w, agents[0]); return nil }},
		{"preset", func() error { return w.SetPreset("1") }},
		{"preset back", func() error { return w.SetPreset("4") }},
		{"hide admirals", w.ToggleSup},
		{"show admirals", w.ToggleSup},
		{"apply again", w.Apply},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if s, _ := w.Read(); len(s.Sups) == 2 {
			if h := paneHeight(t, c, sup2); h != 3 {
				t.Fatalf("after %s the second admiral is %d rows, want 3", st.name, h)
			}
		}
	}
}

// A drag after the shrink is adopted too: the user can grow it back.
func TestAdmiralDragIsAdopted(t *testing.T) {
	c, w, _, sup2 := setupTwoAdmirals(t, 2)
	c.Run("resize-pane", "-t", sup2, "-y", "3")
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	c.Run("resize-pane", "-t", sup2, "-y", "20")
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if h := paneHeight(t, c, sup2); h != 20 {
		t.Fatalf("second admiral %d rows after a drag to 20", h)
	}
}

func panePID(t *testing.T, c *tmux.Client, id string) string {
	t.Helper()
	out, err := c.Run("display-message", "-p", "-t", id, "#{pane_pid}")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func paneWindow(c *tmux.Client, id string) string {
	out, _ := c.Run("display-message", "-p", "-t", id, "#{window_name}")
	return strings.TrimSpace(out)
}

// An admiral stranded in another window (two-monitor mode undone after main
// was recreated) is moved back under main by a forced apply, the same
// process still running, and a second apply leaves it there.
func TestApplyGathersStrandedAdmiral(t *testing.T) {
	c, w, _ := setupWall(t, 2)
	s, _ := w.Read()
	stray, err := c.Run("new-window", "-d", "-t", "f:", "-n", "admiral", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Fatal(err)
	}
	c.SetPaneOption(stray, "@role", "sup")
	c.SetPaneOption(stray, "@fleet_admiral", "personal")
	pid := panePID(t, c, stray)
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	if paneWindow(c, stray) != "admiral" {
		t.Fatal("the cached apply looked outside the main window")
	}
	for i := range 2 {
		if err := w.Apply(); err != nil {
			t.Fatal(err)
		}
		if got := paneWindow(c, stray); got != "main" {
			t.Fatalf("apply %d: stranded admiral in window %q, want main", i, got)
		}
	}
	if got := panePID(t, c, stray); got != pid {
		t.Errorf("admiral process changed: pid %s -> %s", pid, got)
	}
	geo := func(id string) (left, top int) {
		out, _ := c.Run("display-message", "-p", "-t", id, "#{pane_left} #{pane_top}")
		fmt.Sscan(out, &left, &top)
		return
	}
	ml, mt := geo(s.Sups[0])
	pl, pt := geo(stray)
	if pl != ml || pt <= mt {
		t.Errorf("personal at left %d top %d, want under main (left %d top %d)", pl, pt, ml, mt)
	}
	if s, _ := w.Read(); len(s.Sups) != 2 || s.SupNames[1] != "personal" {
		t.Errorf("sups %v", s.SupNames)
	}
}

// With every admiral hidden (Alt-s), apply does not drag one back alone.
func TestApplyLeavesAdmiralsHiddenWithMain(t *testing.T) {
	c, w, _, sup2 := setupTwoAdmirals(t, 2)
	if err := w.ToggleSup(); err != nil {
		t.Fatal(err)
	}
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if got := paneWindow(c, sup2); got == "main" {
		t.Error("apply brought one admiral back while main was hidden")
	}
}

// admiral-hide keeps an admiral out through applies and Alt-s; admiral-show
// puts it back under main. The process is never restarted.
func TestHideAndShowAdmiral(t *testing.T) {
	c, w, _, sup2 := setupTwoAdmirals(t, 2)
	pid := panePID(t, c, sup2)
	if err := w.HideAdmiral("main"); err == nil {
		t.Error("hiding main alone should be refused")
	}
	if err := w.HideAdmiral("personal"); err != nil {
		t.Fatal(err)
	}
	w.Apply()
	w.ToggleSup()
	w.ToggleSup()
	if got := paneWindow(c, sup2); got == "main" {
		t.Fatal("a hidden admiral came back on apply or Alt-s")
	}
	if s, _ := w.Read(); len(s.Sups) != 1 {
		t.Fatalf("main not back after Alt-s twice: %v", s.SupNames)
	}
	shown, err := w.ShowAdmiral("personal")
	if err != nil || !shown {
		t.Fatalf("show: %v %v", shown, err)
	}
	if s, _ := w.Read(); len(s.Sups) != 2 || s.SupNames[1] != "personal" {
		t.Fatalf("sups %v", s.SupNames)
	}
	if got := panePID(t, c, sup2); got != pid {
		t.Errorf("admiral process changed: pid %s -> %s", pid, got)
	}
}

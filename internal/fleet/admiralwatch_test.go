package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdmiralPaneExitReportedOnce(t *testing.T) {
	f, r := deadFleet(t, "sleep 60", "", "")
	// Set before the window exists: under -race the pane can exit before a
	// per-pane remain-on-exit lands, and tmux then keeps no exit status.
	if _, err := f.T.Run("set-option", "-gw", "remain-on-exit", "on"); err != nil {
		t.Fatal(err)
	}
	pane, err := f.T.Run("new-window", "-d", "-t", Session, "-P", "-F", "#{pane_id}", "sleep 0.3; exit 3")
	if err != nil {
		t.Fatal(err)
	}
	f.T.SetPaneOption(pane, "@role", "sup")
	f.T.SetPaneOption(pane, "@fleet_admiral", "ops")
	poll(t, f, func() bool { return len(reports(t, f)) > 0 })
	for range 3 {
		poll(t, f, func() bool { return true })
	}
	ms := reports(t, f)
	if len(ms) != 1 || ms[0].From != "ops" || !strings.Contains(ms[0].Text, "admiral ops's pane exited (exit 3)") {
		t.Fatalf("reports %+v", ms)
	}
	if _, pasted := r.get(); len(pasted) != 1 || !strings.HasPrefix(pasted[0], "[fleet] admiral ops's pane exited") {
		t.Fatalf("wake %q", pasted)
	}
}

// TestDeadOverviewRespawns: an overview pane that quit or crashed gets its
// process back on the next poll, at most once per ovRespawnGap.
func TestDeadOverviewRespawns(t *testing.T) {
	f, _ := deadFleet(t, "sleep 60", "", "")
	runs := filepath.Join(t.TempDir(), "runs")
	// Set before the window exists: the pane exits at once, and a window
	// gone before its own remain-on-exit is set never respawns.
	if _, err := f.T.Run("set-option", "-gw", "remain-on-exit", "on"); err != nil {
		t.Fatal(err)
	}
	pane, err := f.T.Run("new-window", "-d", "-t", Session, "-P", "-F", "#{pane_id}", "echo x >> "+runs+"; exit 1")
	if err != nil {
		t.Fatal(err)
	}
	f.T.SetPaneOption(pane, "remain-on-exit", "on")
	f.T.SetPaneOption(pane, "@role", "ov")
	count := func() int { b, _ := os.ReadFile(runs); return strings.Count(string(b), "x") }
	poll(t, f, func() bool { return count() >= 2 })
	for range 3 {
		poll(t, f, func() bool { return true })
	}
	if n := count(); n != 2 {
		t.Fatalf("overview ran %d times, want 2 (one respawn inside ovRespawnGap)", n)
	}
}

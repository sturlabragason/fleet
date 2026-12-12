package main

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/supervisor"
)

// fleet up after a reboot resumes each admiral that was running under the
// earlier boot on its recorded session; one whose resume dies starts fresh
// with a handoff, and one saved under this boot starts fresh as before
// (ADR-297).
func TestAdmiralsResumeAfterReboot(t *testing.T) {
	f, _ := admiralFleet(t)
	// The flaky resume must be seen dead within the start window; 400ms is
	// too short for sh to exit on a loaded -race CI runner.
	t.Setenv("FLEET_ADMIRAL_START_WAIT", "3s")
	boot := "boot-1"
	orig := supervisor.BootID
	t.Cleanup(func() { supervisor.BootID = orig })
	supervisor.BootID = func() string { return boot }
	for _, a := range []struct{ name, prof, id string }{{"res", "res", "sess-r"}, {"flaky", "flaky", "sess-f"}} {
		if _, err := supervisor.Add(f.Home, a.name, a.prof, 5); err != nil {
			t.Fatal(err)
		}
		supervisor.SaveOf(f.Home, a.name, supervisor.Session{SessionID: a.id, Profile: a.prof, PaneID: "%99", Started: time.Now().Add(-time.Hour), Generation: 2})
	}
	if _, err := supervisor.Add(f.Home, "same", "res", 5); err != nil {
		t.Fatal(err)
	}
	boot = "boot-2"
	supervisor.SaveOf(f.Home, "same", supervisor.Session{SessionID: "sess-s", Profile: "res", PaneID: "%98", Generation: 1})

	ensureAdmirals(f)

	s, _ := supervisor.LoadOf(f.Home, "res")
	if sc := paneFmt(t, f, s.PaneID, "#{pane_start_command}"); !strings.Contains(sc, "--resume sess-r") || s.SessionID != "sess-r" || s.Generation != 2 || s.Boot != "boot-2" {
		t.Errorf("res not resumed: %q %+v", sc, s)
	}
	s, _ = supervisor.LoadOf(f.Home, "flaky")
	if sc := paneFmt(t, f, s.PaneID, "#{pane_start_command}"); s.SessionID == "sess-f" || s.Previous != "sess-f" || !strings.Contains(sc, "--sid "+s.SessionID) {
		t.Errorf("flaky not started fresh: %q %+v", sc, s)
	}
	if h, _, _ := supervisor.ReadHandoffOf(f.Home, "flaky"); !strings.Contains(h, "Previous session: sess-f") {
		t.Errorf("flaky handoff %q", h)
	}
	s, _ = supervisor.LoadOf(f.Home, "same")
	if sc := paneFmt(t, f, s.PaneID, "#{pane_start_command}"); strings.Contains(sc, "--resume") || s.SessionID == "sess-s" {
		t.Errorf("same-boot admiral resumed: %q %+v", sc, s)
	}
}

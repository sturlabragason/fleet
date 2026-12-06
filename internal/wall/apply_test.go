package wall

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/tmux"
)

// Finding 3: `mouse on` lets the user drag borders, so the real layout drifts
// from the cached @fleet_layout. An explicit apply must force a real
// select-layout (and the admiral resize that follows it); only the
// refresh-driven ApplyCached may trust the cache.
func TestApplyForcesThroughADriftedCache(t *testing.T) {
	c, w, agents := setupWall(t, 3)
	for _, p := range agents {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if w.opt("@fleet_layout") == "" {
		t.Fatal("no cached layout after apply")
	}
	s, _ := w.Read()
	supW := func() string {
		out, _ := c.Run("display-message", "-p", "-t", s.Sups[0], "#{pane_width}")
		return strings.TrimSpace(out)
	}
	want := supW()
	// The user drags the admiral border; the rendered layout is unchanged,
	// so @fleet_layout still matches and a cached apply is a no-op.
	c.Run("resize-pane", "-t", s.Sups[0], "-x", "60")
	if supW() == want {
		t.Skip("tmux did not drift the layout")
	}
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	if supW() == want {
		t.Error("ApplyCached re-applied despite an unchanged cached layout")
	}
	// The explicit apply forces through and un-wedges the wall.
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if got := supW(); got != want {
		t.Errorf("Apply did not force through the drifted cache: sup width %s, want %s", got, want)
	}
}

// A re-layout must move neither the user nor #{pane_last}: a moved focus
// would, through the pane-focus-in hook, move the target slot too.
func TestApplyLeavesFocusAndLastPaneAlone(t *testing.T) {
	c, w, agents := setupWall(t, 3)
	noTarget(t, w)
	for _, p := range agents {
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	s, _ := w.Read()
	// I was in a wall pane, then went to the overview to pick the next agent.
	c.Run("select-pane", "-t", s.Wall[0].ID)
	c.Run("select-pane", "-t", s.Ov)
	active := func() string {
		out, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
		return strings.TrimSpace(out)
	}
	last := func() string {
		ps, _ := c.ListPanes("f:main")
		for _, p := range ps {
			if p.Last {
				return p.ID
			}
		}
		return ""
	}
	wantActive, wantLast := active(), last()
	if wantLast != s.Wall[0].ID {
		t.Fatalf("setup: pane_last is %s, want the wall pane %s", wantLast, s.Wall[0].ID)
	}
	for _, apply := range []func() error{w.Apply, w.ApplyCached, w.Apply} {
		if err := apply(); err != nil {
			t.Fatal(err)
		}
		if got := active(); got != wantActive {
			t.Fatalf("apply moved the user: active %s, want %s", got, wantActive)
		}
		if got := last(); got != wantLast {
			t.Fatalf("apply rewrote pane_last: %s, want %s", got, wantLast)
		}
	}
}

// Two applies racing from independent snapshots would scramble pane order, so
// the second one backs off while the first holds the lock.
func TestApplyLockKeepsConcurrentAppliesOut(t *testing.T) {
	c, w, agents := setupWall(t, 3)
	for _, p := range agents {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	s, _ := w.Read()
	// Another process is mid-apply.
	w.setOpt("@fleet_applying", strconv.FormatInt(time.Now().Add(applyLockTTL).UnixNano(), 10))
	c.Run("resize-pane", "-t", s.Sups[0], "-x", "60")
	supW := func() string {
		out, _ := c.Run("display-message", "-p", "-t", s.Sups[0], "#{pane_width}")
		return strings.TrimSpace(out)
	}
	if supW() != "60" {
		t.Skip("tmux refused the drag")
	}
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if supW() != "60" {
		t.Error("apply ran while another process held the lock")
	}
	// A stale lock (a crashed apply) must not block the wall forever.
	w.setOpt("@fleet_applying", strconv.FormatInt(time.Now().Add(-time.Minute).UnixNano(), 10))
	if err := w.Apply(); err != nil {
		t.Fatal(err)
	}
	if supW() == "60" {
		t.Error("a stale lock wedged the wall")
	}
}

// geometry is every pane of the main window in window order: id, left, top,
// width, height.
func geometry(t *testing.T, c *tmux.Client) []string {
	t.Helper()
	out, err := c.Run("list-panes", "-t", "f:main", "-F", "#{pane_id} #{pane_left} #{pane_top} #{pane_width} #{pane_height}")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out), "\n")
}

func activePane(c *tmux.Client) string {
	out, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
	return strings.TrimSpace(out)
}

// focusHook is what the pane-focus-in hook does (cmd/fleet/up.go): a focused
// wall pane becomes the target, then `fleet wall refresh` (ApplyCached).
func focusHook(t *testing.T, c *tmux.Client, w *Wall, pane string) {
	t.Helper()
	if _, err := c.Run("select-pane", "-t", pane); err != nil {
		t.Fatal(err)
	}
	role, _ := c.Run("display-message", "-p", "-t", pane, "#{@role}")
	if strings.TrimSpace(role) == "wall" {
		w.setOpt("@fleet_target", pane)
	}
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
}

// Clicking moves nothing: focusing a wall pane, then the overview, leaves
// every pane's position, size and window order alone (the user: "whenever I
// click something it moves the panels around"). A card into the ▶ pane then
// changes only that slot's occupant.
func TestClicksDoNotMovePanes(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	fillWall(t, w, agents)
	w.setOpt("@fleet_emphasis", "1") // the harder case: clicks must not move panes even with emphasis on
	c.SetPaneOption(agents[2], "@fleet_status", "waiting")
	c.SetPaneOption(agents[2], "@fleet_status_since", strconv.FormatInt(time.Now().Add(-time.Minute).UnixNano(), 10))
	if err := w.ApplyCached(); err != nil { // emphasis settles on the waiting pane
		t.Fatal(err)
	}
	s, _ := w.Read()
	before := geometry(t, c)
	focusHook(t, c, w, agents[0])
	if got := geometry(t, c); strings.Join(got, "\n") != strings.Join(before, "\n") {
		t.Fatalf("focusing a wall pane moved panes:\n%s\n->\n%s", strings.Join(before, "\n"), strings.Join(got, "\n"))
	}
	if got := w.opt("@fleet_target"); got != agents[0] {
		t.Fatalf("target %q, want %s", got, agents[0])
	}
	focusHook(t, c, w, s.Ov)
	if got := geometry(t, c); strings.Join(got, "\n") != strings.Join(before, "\n") {
		t.Fatalf("focusing the overview moved panes:\n%s\n->\n%s", strings.Join(before, "\n"), strings.Join(got, "\n"))
	}
	// A card into ▶ (a0's slot): a4 takes a0's exact geometry, all else stays.
	if ok, err := w.Show(agents[4]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	after := geometry(t, c)
	if len(after) != len(before) {
		t.Fatalf("pane count changed:\n%v\n->\n%v", before, after)
	}
	for i := range before {
		want := before[i]
		if strings.HasPrefix(want, agents[0]+" ") {
			want = agents[4] + strings.TrimPrefix(want, agents[0])
		}
		if after[i] != want {
			t.Errorf("pane %d: %q -> %q, want %q", i, before[i], after[i], want)
		}
	}
}

// With a current snapshot the overview's per-poll reads (cached apply, on
// wall, pins, target) run no tmux at all; a snapshot showing work to do
// hands the apply to tmux (ADR-98).
func TestSnapshotPollRunsNoTmux(t *testing.T) {
	c, w, agents := setupWall(t, 3)
	for _, p := range agents {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.TogglePin(agents[1]); err != nil {
		t.Fatal(err)
	}
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	wantOn, wantPins, wantTarget := w.OnWall(), w.Pinned(), w.TargetAgent()
	s, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	execs := 0
	c.OnRun = func([]string) { execs++ }
	defer func() { c.OnRun = nil }()
	ws := w.WithSnapshot(s)
	if err := ws.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	on, pins, target := ws.OnWall(), ws.Pinned(), ws.TargetAgent()
	if execs != 0 {
		t.Errorf("snapshot poll ran %d tmux commands, want 0", execs)
	}
	if fmt.Sprint(on) != fmt.Sprint(wantOn) || fmt.Sprint(pins) != fmt.Sprint(wantPins) || target != wantTarget {
		t.Errorf("snapshot read on=%v pins=%v target=%q, live on=%v pins=%v target=%q", on, pins, target, wantOn, wantPins, wantTarget)
	}

	win, _ := s.Window(w.Target)
	win["@fleet_layout"] = "stale"
	if err := w.WithSnapshot(s).ApplyCached(); err != nil {
		t.Fatal(err)
	}
	if execs == 0 {
		t.Error("a snapshot with a different layout did not go to tmux")
	}
}

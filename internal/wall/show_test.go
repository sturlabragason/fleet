package wall

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/tmux"
)

func TestHideFocused(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	ov, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	c.SetPaneOption(ov, "@role", "ov")
	p, _ := c.Spawn("f", "ag-a", "", nil, "cat")
	c.SetPaneOption(p, "@fleet_agent", "a")
	w := New(c, "f")
	w.Show(p) // focuses p
	if err := w.HideFocused(); err != nil || len(w.OnWall()) != 0 {
		t.Fatalf("not hidden: %v %v", err, w.OnWall())
	}
	c.Run("select-pane", "-t", ov)
	if err := w.HideFocused(); err != nil {
		t.Fatal(err)
	}
	if s, _ := w.Read(); s.Ov != ov {
		t.Error("overview must stay")
	}
}

// The waiting pane stays on the wall; an idle one is evicted instead.
func TestEvictionKeepsWaitingPaneOnTheWall(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	c.SetPaneOption(agents[0], "@fleet_status", "waiting")
	c.SetPaneOption(agents[0], "@fleet_status_since", "1")
	for _, p := range agents {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	on := w.OnWall()
	if len(on) != 4 || !on["a0"] || on["a1"] {
		t.Fatalf("on wall: %v (a0 waiting must stay, idle a1 must go)", on)
	}
}

// Nothing is evictable: Show must leave the wall alone and return nil.
func TestShowRefusesWhenEveryPaneNeedsAttention(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	for _, p := range agents[:4] {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		c.SetPaneOption(p, "@fleet_status", "waiting")
		time.Sleep(2 * time.Millisecond)
	}
	noTarget(t, w)
	before := w.OnWall()
	ok, err := w.Show(agents[4])
	if err != nil {
		t.Fatalf("a full, all-waiting wall is a normal outcome: %v", err)
	}
	// Finding 4: a refusal must be visible to the caller, not reported as success.
	if ok {
		t.Error("Show reported success for a pane it refused to join")
	}
	after := w.OnWall()
	if len(after) != 4 || after["a4"] {
		t.Fatalf("wall changed: %v -> %v", before, after)
	}
}

// DESIGN §5e: a card goes into the target slot, in place — same position,
// same size, nothing else moves — and the target stays on that slot.
func TestShowReplacesTheTarget(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	fillWall(t, w, agents)
	x := agents[1]
	w.setOpt("@fleet_target", x) // I clicked a1, then a card
	before := slots(t, c)
	idx := slotIndex(before, x)
	if idx < 0 {
		t.Fatalf("%s not on the wall: %v", x, before)
	}
	ok, err := w.Show(agents[4])
	if err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	after := slots(t, c)
	if len(after) != len(before) {
		t.Fatalf("wall size changed: %v -> %v", before, after)
	}
	// The incoming pane sits in exactly the slot a1 had.
	wantSlot := strings.Replace(before[idx], x+" ", agents[4]+" ", 1)
	if after[idx] != wantSlot {
		t.Errorf("slot %d is %q, want %q", idx, after[idx], wantSlot)
	}
	// Nothing else moved or resized.
	for i := range before {
		if i != idx && before[i] != after[i] {
			t.Errorf("slot %d moved: %q -> %q", i, before[i], after[i])
		}
	}
	// a1 went back to its own window, named after the agent.
	if on := w.OnWall(); on["a1"] || !on["a4"] {
		t.Errorf("on wall: %v", on)
	}
	win, _ := c.Run("display-message", "-p", "-t", x, "#{window_name}")
	if strings.TrimSpace(win) != "ag-a1" {
		t.Errorf("replaced pane landed in window %q, want ag-a1", win)
	}
	if got := w.opt("@fleet_target"); got != agents[4] {
		t.Errorf("target %q, want it to stay on the slot (now %s)", got, agents[4])
	}
	if got := w.opt("@fleet_undo"); got != agents[4]+" "+x+" a1" {
		t.Errorf("@fleet_undo %q, want %q", got, agents[4]+" "+x+" a1")
	}
	if got := w.TargetAgent(); got != "a4" {
		t.Errorf("TargetAgent %q, want a4", got)
	}
}

// The target is replaced even when the wall has free slots (before ADR-31 a
// card appended there, and only a full wall reused a slot).
func TestShowReplacesTheTargetOnAWallWithRoom(t *testing.T) {
	c, w, agents := setupWall(t, 3)
	for _, p := range agents[:2] {
		noTarget(t, w)
		if ok, err := w.Show(p); err != nil || !ok {
			t.Fatalf("show %s: %v %v", p, ok, err)
		}
	}
	w.setOpt("@fleet_target", agents[0])
	before := slots(t, c)
	if ok, err := w.Show(agents[2]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	after := slots(t, c)
	if len(after) != 2 {
		t.Fatalf("appended instead of replacing: %v -> %v", before, after)
	}
	if on := w.OnWall(); on["a0"] || !on["a1"] || !on["a2"] {
		t.Errorf("on wall: %v, want a2 in a0's slot", on)
	}
	if after[slotIndex(before, agents[0])] != strings.Replace(before[slotIndex(before, agents[0])], agents[0]+" ", agents[2]+" ", 1) {
		t.Errorf("a2 not in a0's slot: %v -> %v", before, after)
	}
}

// Place (team show) ignores the target slot: members fill the wall instead of
// replacing each other in ▶.
func TestPlaceIgnoresTheTarget(t *testing.T) {
	_, w, agents := setupWall(t, 3)
	for _, p := range agents {
		w.setOpt("@fleet_target", agents[0])
		if ok, err := w.Place(p); err != nil || !ok {
			t.Fatalf("place %s: %v %v", p, ok, err)
		}
	}
	if on := w.OnWall(); !on["a0"] || !on["a1"] || !on["a2"] {
		t.Errorf("on wall: %v, want all three", on)
	}
}

// An explicit card click beats class-1 protection: a waiting target is still
// replaced.
func TestShowReplacesAWaitingTarget(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	fillWall(t, w, agents)
	x := agents[1]
	c.SetPaneOption(x, "@fleet_status", "waiting")
	c.SetPaneOption(x, "@fleet_status_since", "1")
	w.setOpt("@fleet_target", x)
	if ok, err := w.Show(agents[4]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	if on := w.OnWall(); on["a1"] || !on["a4"] {
		t.Errorf("a waiting target must still be replaced: %v", on)
	}
}

// A pinned target is never replaced: with room the card appends, on a full
// wall the class/LRU fallback picks an evictable pane.
func TestShowDoesNotReplaceAPinnedTarget(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	for _, p := range agents[:3] {
		noTarget(t, w)
		if ok, err := w.Show(p); err != nil || !ok {
			t.Fatalf("show %s: %v %v", p, ok, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	x := agents[1]
	c.SetPaneOption(x, "@fleet_pin", "1")
	w.setOpt("@fleet_target", x)
	if ok, err := w.Show(agents[3]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	if on := w.OnWall(); len(on) != 4 || !on["a1"] || !on["a3"] {
		t.Errorf("pinned target with room: want a3 appended, got %v", on)
	}
	w.setOpt("@fleet_target", x)
	if ok, err := w.Show(agents[4]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	on := w.OnWall()
	if !on["a1"] {
		t.Error("pinned target was replaced")
	}
	if !on["a4"] || len(on) != 4 || on["a0"] {
		t.Errorf("fallback should evict the LRU a0: %v", on)
	}
}

// A target that left the wall counts as no target: the old rules apply.
func TestShowWithAStaleTargetUsesTheOldRules(t *testing.T) {
	c, w, agents := setupWall(t, 5)
	fillWall(t, w, agents)
	w.setOpt("@fleet_target", agents[4]) // hidden, not on the wall
	if ok, err := w.Show(agents[4]); err != nil || !ok {
		t.Fatalf("show: %v %v", ok, err)
	}
	if on := w.OnWall(); len(on) != 4 || on["a0"] || !on["a4"] {
		t.Errorf("stale target: want LRU a0 evicted, got %v", on)
	}
	// Hiding the target clears it.
	if err := w.Hide(agents[4]); err != nil {
		t.Fatal(err)
	}
	if got := w.opt("@fleet_target"); got != "" {
		t.Errorf("hidden target kept: %q", got)
	}
	_ = c
}

// The overview keeps keyboard focus through repeated Tab (Next) and card
// clicks (KeepFocus Show): a second key press must reach the overview, not
// the agent the first one put on the wall.
func TestNextAndKeepFocusShowLeaveTheOverviewFocused(t *testing.T) {
	c, w, agents := setupWall(t, 6)
	fillWall(t, w, agents)
	for i, p := range agents[3:6] {
		c.SetPaneOption(p, "@fleet_status", "waiting")
		c.SetPaneOption(p, "@fleet_status_since", strconv.Itoa(100+i))
	}
	s, _ := w.Read()
	focusHook(t, c, w, agents[1]) // a1 is ▶
	focusHook(t, c, w, s.Ov)
	for i := range 2 {
		name, ok, err := w.Next(1)
		if err != nil || !ok || name == "" {
			t.Fatalf("next %d: %q %v %v", i, name, ok, err)
		}
		if got := activePane(c); got != s.Ov {
			t.Fatalf("next %d (%s) moved focus to %s, want the overview %s", i, name, got, s.Ov)
		}
	}
	w.KeepFocus = true
	for _, p := range []string{agents[0], agents[5], agents[2]} { // on wall, swap in, on wall
		if ok, err := w.Show(p); err != nil || !ok {
			t.Fatalf("show %s: %v %v", p, ok, err)
		}
		if got := activePane(c); got != s.Ov {
			t.Fatalf("show %s moved focus to %s, want the overview %s", p, got, s.Ov)
		}
		if got := w.opt("@fleet_target"); got != p {
			t.Errorf("show %s: target %q", p, got)
		}
	}
	noTarget(t, w)
	if err := w.Hide(agents[0]); err != nil { // room again: the join path
		t.Fatal(err)
	}
	if ok, err := w.Show(agents[0]); err != nil || !ok {
		t.Fatalf("join: %v %v", ok, err)
	}
	if got := activePane(c); got != s.Ov {
		t.Errorf("join moved focus to %s, want the overview %s", got, s.Ov)
	}
	if got := w.opt("@fleet_target"); got != agents[0] {
		t.Errorf("join: target %q", got)
	}
}

// A pane on the wall in view-mode (a run-shell's output over it) looks gone;
// showing it again leaves that mode so the agent is back in view.
func TestShowLeavesViewMode(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	ov, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	c.SetPaneOption(strings.TrimSpace(ov), "@role", "ov")
	p, _ := c.Spawn("f", "ag-a", "", nil, "cat")
	c.SetPaneOption(p, "@fleet_agent", "a")
	w := New(c, "f")
	if ok, err := w.Show(p); !ok || err != nil {
		t.Fatalf("show: %v %v", ok, err)
	}
	if _, err := c.Run("run-shell", "-t", p, "echo side pane pomodoro closed"); err != nil {
		t.Fatal(err)
	}
	if m, _ := c.Run("display-message", "-p", "-t", p, "#{pane_mode}"); strings.TrimSpace(m) != "view-mode" {
		t.Skipf("run-shell output did not open view-mode (mode %q)", m)
	}
	if ok, err := w.Show(p); !ok || err != nil {
		t.Fatalf("show again: %v %v", ok, err)
	}
	if m, _ := c.Run("display-message", "-p", "-t", p, "#{pane_mode}"); strings.TrimSpace(m) != "" {
		t.Errorf("pane mode after show = %q, want none", m)
	}
}

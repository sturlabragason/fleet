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

// noTarget clears the target slot (Esc in the overview), so Show takes the
// append / class+LRU rules instead of replacing the target (DESIGN §5e).
func noTarget(t *testing.T, w *Wall) {
	t.Helper()
	if err := w.Untarget(); err != nil {
		t.Fatal(err)
	}
}

func TestFiveOntoFourSlots(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	sup, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "300", "-y", "80", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	ov, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(sup, "@role", "sup")
	c.SetPaneOption(ov, "@role", "ov")
	var agents []string
	for i := range 5 {
		name := fmt.Sprintf("a%d", i)
		p, _ := c.Spawn("f", "ag-"+name, "", nil, "cat")
		c.SetPaneOption(p, "@fleet_agent", name)
		agents = append(agents, p)
	}
	w := New(c, "f")
	for _, p := range agents {
		noTarget(t, w)
		if _, err := w.Show(p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	on := w.OnWall()
	if len(on) != 4 || on["a0"] {
		t.Fatalf("on wall: %v (a0 should be evicted)", on)
	}
	s, _ := w.Read()
	if len(s.Sups) == 0 || s.Ov == "" || len(s.Wall) != 4 {
		t.Fatalf("state %+v", s)
	}
	if w, _ := c.Run("display", "-p", "-t", sup, "#{pane_width}"); w != "90" {
		t.Errorf("sup width %s", w)
	}
	if err := w.SetPreset("1"); err != nil {
		t.Fatal(err)
	}
	if on := w.OnWall(); len(on) != 1 || !on["a4"] {
		t.Errorf("preset 1 kept %v, want most recent a4", on)
	}
	if err := w.SetPreset("4"); err != nil {
		t.Fatal(err)
	}
	if on := w.OnWall(); len(on) != 4 || !on["a4"] || !on["a3"] || on["a0"] {
		t.Errorf("preset 4 after 1 = %v, want a4 plus 3 most recent hidden (not a0)", on)
	}
	if err := w.ToggleSup(); err != nil {
		t.Fatal(err)
	}
	if s, _ := w.Read(); len(s.Sups) > 0 {
		t.Error("sup still visible")
	}
	if err := w.ToggleSup(); err != nil {
		t.Fatal(err)
	}
	if s, _ := w.Read(); len(s.Sups) == 0 {
		t.Error("sup not restored")
	}
}

// setupWall makes a main window with an admiral, an overview and n agent
// panes in hidden windows, on a throwaway socket.
func setupWall(t *testing.T, n int) (*tmux.Client, *Wall, []string) {
	t.Helper()
	return setupWallSize(t, n, 300, 80)
}

// setupWallSize is setupWall on a window of a given size, for the floor tests.
func setupWallSize(t *testing.T, n, x, y int) (*tmux.Client, *Wall, []string) {
	t.Helper()
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	sup, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", strconv.Itoa(x), "-y", strconv.Itoa(y), "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	ov, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(sup, "@role", "sup")
	c.SetPaneOption(ov, "@role", "ov")
	var agents []string
	for i := range n {
		name := fmt.Sprintf("a%d", i)
		p, _ := c.Spawn("f", "ag-"+name, "", nil, "cat")
		c.SetPaneOption(p, "@fleet_agent", name)
		c.SetPaneOption(p, "@fleet_status", "idle")
		agents = append(agents, p)
	}
	return c, New(c, "f"), agents
}

// slotOf returns the wall panes of the main window as "id WxH" in order.
func slots(t *testing.T, c *tmux.Client) []string {
	t.Helper()
	ps, err := c.ListPanes("f:main")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range ps {
		if p.Role == "wall" {
			out = append(out, fmt.Sprintf("%s %dx%d", p.ID, p.Width, p.Height))
		}
	}
	return out
}

// fillWall shows the first four agents and leaves the wall full.
func fillWall(t *testing.T, w *Wall, agents []string) {
	t.Helper()
	for _, p := range agents[:4] {
		noTarget(t, w)
		if ok, err := w.Show(p); err != nil || !ok {
			t.Fatalf("show %s: %v %v", p, ok, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// slotIndex is the position of pane among the wall slots, -1 if absent.
func slotIndex(sl []string, pane string) int {
	for i, x := range sl {
		if strings.HasPrefix(x, pane+" ") {
			return i
		}
	}
	return -1
}

// With no target and a full wall, the pane a card would evict carries
// @fleet_next_out (the dim "next out" in its title); a target clears it.
func TestNextOutMarksTheEvictionCandidate(t *testing.T) {
	_, w, agents := setupWall(t, 5)
	fillWall(t, w, agents)
	noTarget(t, w)
	if got := w.opt("@fleet_next_out"); got != agents[0] {
		t.Errorf("next out %q, want the LRU %s", got, agents[0])
	}
	w.setOpt("@fleet_target", agents[2])
	if err := w.ApplyCached(); err != nil {
		t.Fatal(err)
	}
	if got := w.opt("@fleet_next_out"); got != "" {
		t.Errorf("next out %q with a target, want none", got)
	}
}

// Add appends without replacing; on a full wall the preset steps up, at 9 it
// refuses.
func TestAddStepsThePresetUp(t *testing.T) {
	_, w, agents := setupWall(t, 10)
	fillWall(t, w, agents) // preset 4, full, target on a3
	if ok, err := w.Add(agents[4]); err != nil || !ok {
		t.Fatalf("add: %v %v", ok, err)
	}
	if on := w.OnWall(); len(on) != 5 {
		t.Errorf("add replaced instead of appending: %v", on)
	}
	if p := w.opt("@fleet_wall"); p != "6" {
		t.Errorf("preset %q, want 6", p)
	}
	for _, p := range agents[5:9] {
		if ok, err := w.Add(p); err != nil || !ok {
			t.Fatalf("add %s: %v %v", p, ok, err)
		}
	}
	if on, p := w.OnWall(), w.opt("@fleet_wall"); len(on) != 9 || p != "9" {
		t.Fatalf("on wall %d preset %s, want 9 and 9", len(on), p)
	}
	ok, err := w.Add(agents[9])
	if err != nil || ok {
		t.Errorf("tenth add: %v %v, want a refusal", ok, err)
	}
	if on := w.OnWall(); len(on) != 9 || on["a9"] {
		t.Errorf("tenth add changed the wall: %v", on)
	}
}

// Next walks the waiting agents through the target slot, longest wait first,
// wrapping both ways.
func TestNextWalksWaitingAgents(t *testing.T) {
	c, w, agents := setupWall(t, 4)
	if got, _, err := w.Next(1); err != nil || got != "" {
		t.Fatalf("nothing waiting: %q %v", got, err)
	}
	// a2 waited longest, then a0, then a3. a1 is idle.
	for p, since := range map[string]string{agents[2]: "100", agents[0]: "200", agents[3]: "300"} {
		c.SetPaneOption(p, "@fleet_status", "waiting")
		c.SetPaneOption(p, "@fleet_status_since", since)
	}
	noTarget(t, w)
	if ok, err := w.Show(agents[1]); err != nil || !ok { // target holds a1, not waiting
		t.Fatal(ok, err)
	}
	var got []string
	for _, d := range []int{1, 1, 1, 1, -1, -1} {
		name, ok, err := w.Next(d)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		got = append(got, name)
	}
	if s := strings.Join(got, ","); s != "a2,a0,a3,a2,a3,a0" {
		t.Errorf("order %s, want a2,a0,a3,a2,a3,a0", s)
	}
	if on := w.OnWall(); len(on) != 1 || !on["a0"] {
		t.Errorf("Next must cycle one slot: %v", on)
	}
}

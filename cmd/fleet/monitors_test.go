package main

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

func TestTerminalArgv(t *testing.T) {
	t.Parallel()
	cmd := []string{"/bin/fleet", "wall", "attach"}
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			if slices.Contains(names, n) {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	for _, c := range []struct {
		override, term string
		look           func(string) (string, error)
		want           []string
	}{
		{"foot --app-id fleet", "kitty", has("ptyxis"), []string{"foot", "--app-id", "fleet", "/bin/fleet", "wall", "attach"}},
		{"", "/usr/bin/alacritty", has(), []string{"/usr/bin/alacritty", "-e", "/bin/fleet", "wall", "attach"}},
		{"", "kitty", has(), []string{"kitty", "/bin/fleet", "wall", "attach"}},
		{"", "myterm", has(), []string{"myterm", "-e", "/bin/fleet", "wall", "attach"}},
		{"", "", has("xterm", "ptyxis"), []string{"/usr/bin/ptyxis", "--", "/bin/fleet", "wall", "attach"}},
		{"", "", has("gnome-terminal"), []string{"/usr/bin/gnome-terminal", "--window", "--", "/bin/fleet", "wall", "attach"}},
		{"", "", has(), nil},
	} {
		got, ok := terminalArgv(c.override, c.term, c.look, cmd)
		if ok != (c.want != nil) || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q %q: got %v %v, want %v", c.override, c.term, got, ok, c.want)
		}
	}
}

// Two monitors and back on a real tmux server (ADR-316): the admirals and
// the overview leave the main window for the admiral window, main holds the
// wall alone, the idle pane keeps main open when the wall empties, Alt-s
// toggles the admiral column, and --monitors 1 puts everything back. The
// mirror layout of ADR-315 converts on the next split.
// monitorsFixture is a one-window fleet on its own tmux server: two
// admirals (main and print), the overview and one wall pane in main.
func monitorsFixture(t *testing.T) (c *tmux.Client, f *fleet.Fleet, sup, sup2, ov, ag string) {
	t.Helper()
	c = &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	sup, err := c.Run("new-session", "-d", "-s", fleet.Session, "-n", "main", "-x", "300", "-y", "80", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	c.SetPaneOption(sup, "@role", "sup")
	sup2, _ = c.Run("split-window", "-d", "-v", "-t", sup, "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(sup2, "@role", "sup")
	c.SetPaneOption(sup2, "@fleet_admiral", "print")
	ov, _ = c.Run("split-window", "-d", "-h", "-t", sup, "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ov, "@role", "ov")
	ag, _ = c.Run("split-window", "-d", "-v", "-t", ov, "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ag, "@role", "wall")
	c.SetPaneOption(ag, "@fleet_agent", "a1")
	return c, &fleet.Fleet{T: c, Exe: "true"}, sup, sup2, ov, ag
}

func TestSplitAndJoinMonitors(t *testing.T) {
	c, f, sup, sup2, ov, ag := monitorsFixture(t)
	w := wall.New(c, fleet.Session)

	roles := func(target string) map[string]string {
		ps, _ := c.ListPanes(target)
		out := map[string]string{}
		for _, p := range ps {
			out[p.ID] = p.Role
		}
		return out
	}
	idles := func() []string {
		var out []string
		for id, r := range roles("") {
			if r == fleet.RoleMirror {
				out = append(out, id)
			}
		}
		return out
	}
	width := func(pane string) string {
		v, _ := c.Run("display-message", "-p", "-t", pane, "#{pane_width}")
		return strings.TrimSpace(v)
	}
	split := func(when string) {
		t.Helper()
		if err := splitMonitors(f); err != nil {
			t.Fatal(err)
		}
		if got := roles(fleet.Session + ":main"); len(got) != 1 || got[ag] != "wall" {
			t.Errorf("%s: main holds %v, want the wall pane alone", when, got)
		}
		if got := width(ag); got != "300" {
			t.Errorf("%s: wall pane is %s wide, want the whole window (300)", when, got)
		}
		got := roles(fleet.Session + ":" + admiralWindow)
		if len(got) != 3 || got[sup] != "sup" || got[sup2] != "sup" || got[ov] != "ov" {
			t.Errorf("%s: admiral window holds %v, want both admirals and the overview", when, got)
		}
		if got := width(sup); got != "99" {
			t.Errorf("%s: admiral column is %s wide, want a third of 300 (99)", when, got)
		}
		if ids := idles(); len(ids) != 1 || !windowExists(f, wall.IdleWindow) {
			t.Errorf("%s: idle panes %v, want one parked in %s", when, ids, wall.IdleWindow)
		}
		if !twoMonitors(f) || overviewWindow(f) == "" {
			t.Errorf("%s: two monitors %v, overview window %q", when, twoMonitors(f), overviewWindow(f))
		}
	}
	split("split")
	split("split again")

	// The last wall pane leaving keeps main open with the idle pane in it,
	// and the first one back parks it again.
	if err := w.Hide(ag); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":main"); len(got) != 1 || got[idles()[0]] != fleet.RoleMirror {
		t.Errorf("empty wall: main holds %v, want the idle pane", got)
	}
	if _, err := w.Show(ag); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":main"); len(got) != 1 || got[ag] != "wall" {
		t.Errorf("shown again: main holds %v, want the wall pane alone", got)
	}
	// Killing the last wall pane (fleet close) keeps main open too.
	ag2, _ := c.Run("new-window", "-d", "-t", fleet.Session+":", "-n", "ag-a2", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ag2, "@fleet_agent", "a2")
	if err := w.Hide(ag); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Show(ag2); err != nil {
		t.Fatal(err)
	}
	if err := f.KillPane(ag2); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":main"); len(got) != 1 || got[idles()[0]] != fleet.RoleMirror {
		t.Errorf("last wall pane killed: main holds %v, want the idle pane", got)
	}
	if _, err := w.Show(ag); err != nil {
		t.Fatal(err)
	}

	// Preset 1 swaps the only wall pane for another: the new one lands in
	// main, never beside the overview on monitor 1.
	if err := w.SetPreset("1"); err != nil {
		t.Fatal(err)
	}
	ag3, _ := c.Run("new-window", "-d", "-t", fleet.Session+":", "-n", "ag-a3", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ag3, "@fleet_agent", "a3")
	c.Run("select-window", "-t", fleet.Session+":"+admiralWindow) // monitor 1's window is current
	if _, err := w.Place(ag3); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":main"); len(got) != 1 || got[ag3] != "wall" {
		t.Errorf("preset 1 swap: main holds %v, want %s alone", got, ag3)
	}
	if err := f.KillPane(ag3); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Show(ag); err != nil {
		t.Fatal(err)
	}

	// Alt-s hides the admiral column and brings it back at a third.
	if err := toggleMonitorAdmirals(f); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":" + admiralWindow); len(got) != 1 || got[ov] != "ov" {
		t.Errorf("after Alt-s: admiral window holds %v, want the overview alone", got)
	}
	if err := toggleMonitorAdmirals(f); err != nil {
		t.Fatal(err)
	}
	if got := roles(fleet.Session + ":" + admiralWindow); len(got) != 3 || width(sup) != "99" {
		t.Errorf("after Alt-s twice: admiral window holds %v, column %s wide", got, width(sup))
	}

	join := func(when string) {
		t.Helper()
		if _, err := c.Run("new-session", "-d", "-t", "="+fleet.Session, "-s", wallSession); err != nil {
			t.Fatal(err)
		}
		if err := joinMonitors(f); err != nil {
			t.Fatal(err)
		}
		if got := roles(fleet.Session + ":main"); len(got) != 4 || got[ov] != "ov" || got[sup] != "sup" {
			t.Errorf("%s: main holds %v, want admirals, overview and wall", when, got)
		}
		if ids := idles(); len(ids) != 0 {
			t.Errorf("%s: idle panes %v outlived --monitors 1", when, ids)
		}
		if c.HasSession(wallSession) || twoMonitors(f) || overviewWindow(f) != "" {
			t.Errorf("%s: wall session %v, two monitors %v", when, c.HasSession(wallSession), twoMonitors(f))
		}
	}
	join("join")

	// The ADR-315 layout: admirals beside a mirror, overview and wall in main.
	c.Run("set-option", "-g", monitorsOpt, "2")
	c.Run("break-pane", "-d", "-s", sup, "-t", fleet.Session+":", "-n", admiralWindow)
	c.Run("join-pane", "-d", "-v", "-s", sup2, "-t", sup)
	mirror, _ := c.Run("split-window", "-d", "-h", "-f", "-t", sup, "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(mirror, "@role", fleet.RoleMirror)
	split("from ADR-315")
	if got := roles(""); got[mirror] != "" {
		t.Errorf("the ADR-315 mirror %s outlived the conversion", mirror)
	}
	join("join after conversion")
}

// Two-monitor mode outliving monitor 2 (its wall session closed with the
// terminal) is orphaned: `fleet wall apply` puts admirals, overview and wall
// back in one window. A fresh --monitors 2 waiting for its first attach, or
// a live wall session, keeps the split.
func TestOrphanedMonitorsHeal(t *testing.T) {
	c, f, sup, sup2, ov, ag := monitorsFixture(t)
	if err := splitMonitors(f); err != nil {
		t.Fatal(err)
	}
	for _, c0 := range []struct {
		name string
		prep func()
		want bool
	}{
		{"waiting for monitor 2", func() { c.Run("set-option", "-g", monitorsWaitOpt, "1") }, false},
		{"wall session attached", func() {
			c.Run("set-option", "-gu", monitorsWaitOpt)
			c.Run("new-session", "-d", "-t", "="+fleet.Session, "-s", wallSession)
		}, false},
		{"wall session closed", func() { c.Run("kill-session", "-t", "="+wallSession) }, true},
	} {
		c0.prep()
		if got := orphanedMonitors(f); got != c0.want {
			t.Errorf("%s: orphaned %v, want %v", c0.name, got, c0.want)
		}
	}
	if _, err := wallVerb(f, wall.New(c, fleet.Session), []string{"apply"}); err != nil {
		t.Fatal(err)
	}
	ps, _ := c.ListPanes(fleet.Session + ":main")
	got := map[string]bool{}
	for _, p := range ps {
		got[p.ID] = true
	}
	if !got[sup] || !got[sup2] || !got[ov] || !got[ag] || twoMonitors(f) || windowExists(f, admiralWindow) {
		t.Errorf("after apply: main holds %v (want %s %s %s %s), two monitors %v", got, sup, sup2, ov, ag, twoMonitors(f))
	}
}

func TestInsideFleetTmux(t *testing.T) {
	for _, c := range []struct {
		env, sock string
		want      bool
	}{
		{"/tmp/tmux-1/fleet,123,0", "/tmp/tmux-1/fleet", true},
		{"/tmp/tmux-1/default,123,0", "/tmp/tmux-1/fleet", false},
		{"", "/tmp/tmux-1/fleet", false},
	} {
		if got := insideFleetTmux(c.env, c.sock); got != c.want {
			t.Errorf("insideFleetTmux(%q) = %v", c.env, got)
		}
	}
}

package wall

import "strings"

// Two-monitor mode (ADR-316): the overview sits beside the admirals on
// monitor 1, so the main window on monitor 2 holds only the wall. tmux
// closes a window whose last pane leaves it, so a mirror overview, the idle
// pane, anchors main while the wall is empty and waits in a hidden window
// while it is not. Joins onto an empty wall target it as they target the
// overview; the next layout parks it again.

const (
	// MonitorsOption (global) is "2" while two-monitor mode is on.
	MonitorsOption = "@fleet_monitors"
	// IdleRole is the @role of the idle pane, a `fleet ui --mirror`.
	IdleRole = "ov-mirror"
	// IdleWindow holds the idle pane while the wall has panes.
	IdleWindow = "wall-idle"
)

// TwoMonitors reports whether two-monitor mode is on.
func (w *Wall) TwoMonitors() bool {
	v, _ := w.T.Run("show-options", "-gqv", MonitorsOption)
	return strings.TrimSpace(v) == "2"
}

// idlePane is the parked idle pane, "" when there is none.
func (w *Wall) idlePane() string {
	panes, err := w.T.ListPanes("")
	if err != nil {
		return ""
	}
	for _, p := range panes {
		if p.Session == w.session() && p.Role == IdleRole && p.Window == IdleWindow {
			return p.ID
		}
	}
	return ""
}

// idleJoin is the tmux command that brings the parked idle pane into the
// main window before pane leaves it, when main holds only pane; "" and nil
// otherwise (one monitor, or other panes keep the window open).
func (w *Wall) idleJoin(pane string, main []string) (string, []string) {
	if len(main) != 1 || main[0] != pane {
		return "", nil
	}
	idle := w.idlePane()
	if idle == "" {
		return "", nil
	}
	return idle, []string{"join-pane", "-d", "-s", idle, "-t", pane}
}

// Leave runs cmd, a tmux command that takes pane out of the main window
// (break-pane, kill-pane, join-pane elsewhere). When pane is the last pane
// there, the idle pane joins main in the same command list, so no refresh
// can park it in between and the window outlives the move.
func (w *Wall) Leave(pane string, cmd ...string) (string, error) {
	if panes, err := w.T.ListPanes(w.Target); err == nil {
		ids := make([]string, 0, len(panes))
		for _, p := range panes {
			ids = append(ids, p.ID)
		}
		if _, join := w.idleJoin(pane, ids); join != nil {
			cmd = append(append(join, ";"), cmd...)
		}
	}
	return w.T.Run(cmd...)
}

// unpark joins the parked idle pane into a main window that has no overview
// and an empty wall (side panes only), so the window has its anchor before
// the last of them leaves. It reports whether it did.
func (w *Wall) unpark(s *State) bool {
	if s.Ov != "" || len(s.Wall) > 0 || len(s.Panes) == 0 {
		return false
	}
	idle := w.idlePane()
	if idle == "" {
		return false
	}
	_, err := w.T.Run("join-pane", "-d", "-s", idle, "-t", s.Panes[0])
	return err == nil
}

// parkArgs parks the idle pane in its hidden window, unless it has become
// the last pane of main since the state was read: tmux checks that in the
// same command, so a pane leaving meanwhile cannot take main with it.
func (w *Wall) parkArgs(idle string) []string {
	return []string{"if-shell", "-F", "-t", idle, "#{!=:#{window_panes},1}",
		"break-pane -d -s " + idle + " -t " + w.session() + ": -n " + IdleWindow}
}

// anchor is a pane of the main window to join a new pane next to.
func (s *State) anchor() string {
	switch {
	case s.Ov != "":
		return s.Ov
	case len(s.Wall) > 0:
		return s.Wall[len(s.Wall)-1].ID
	case len(s.Panes) > 0:
		return s.Panes[0]
	}
	return ""
}

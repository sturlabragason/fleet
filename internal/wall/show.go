package wall

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// Show brings an agent pane onto the wall (DESIGN.md §5e). A pane already
// there is focused. Otherwise it goes into the target slot (@fleet_target)
// when there is one that is not pinned, full wall or not; without a target it
// is appended if there is room, else the least needed pane is evicted (§5b.1).
// It reports whether the pane ended up on the wall: false with a nil error is
// the normal "wall full, nothing evictable" refusal.
func (w *Wall) Show(pane string) (bool, error) { return w.show(pane, true, !w.KeepFocus) }

// Place is Show without the target slot: append if there is room, else evict
// by class. `fleet team show` uses it, so members fill the wall instead of
// replacing each other in the ▶ slot.
func (w *Wall) Place(pane string) (bool, error) { return w.show(pane, false, !w.KeepFocus) }

// show is Show/Place; selectPane=false leaves keyboard focus where it is.
func (w *Wall) show(pane string, useTarget, selectPane bool) (bool, error) {
	log := logx.For("wall")
	s, err := w.Read()
	if err != nil {
		return false, err
	}
	now := strconv.FormatInt(time.Now().UnixNano(), 10)
	if onWall(s, pane) {
		return w.focus(pane, now, selectPane)
	}
	if index(s.Panes, pane) >= 0 {
		// An admiral or the overview: swapping it into a slot would leave the
		// slot's pane here and rename this window after it.
		return false, fmt.Errorf("pane %s is an admiral or the overview, not an agent pane", pane)
	}
	if t, ok := targetPane(s, w.opt("@fleet_target")); useTarget && ok && !t.Pin {
		w.setOpt("@fleet_undo", undoRecord(pane, t.ID, t.Agent))
		return w.swapInto(pane, t.ID, now)
	}
	slots := s.Slots()
	for len(s.Wall) >= slots {
		id, ok := EvictCandidate(s.Wall)
		if !ok {
			// Everything on the wall needs me: leave it alone and say so.
			msg := FullMsg
			if s.Capped() {
				msg = FloorFullMsg
			}
			w.T.Run("display-message", "-t", w.Target, msg)
			log.Info("wall full, nothing evictable", "pane", pane, "slots", slots, "capped", s.Capped())
			return false, nil
		}
		w.breakOut(id)
		s.Wall = remove(s.Wall, id)
	}
	return w.join(s, pane, now, selectPane)
}

// focus makes a pane already on the wall the target and, with selectPane,
// selects it. A pane in view-mode shows a tmux command's output over the
// agent, so its tile looks gone; focus leaves that mode. Copy mode is the
// user's own scrolling and stays.
func (w *Wall) focus(pane, now string, selectPane bool) (bool, error) {
	if mode, err := w.T.Run("display-message", "-p", "-t", pane, "#{pane_mode}"); err == nil && strings.TrimSpace(mode) == "view-mode" {
		w.T.Run("send-keys", "-t", pane, "-X", "cancel")
	}
	w.T.SetPaneOption(pane, "@fleet_used", now)
	w.setOpt("@fleet_target", pane)
	if !selectPane {
		return true, nil
	}
	_, err := w.T.Run("select-pane", "-t", pane)
	return true, err
}

// join appends a pane as the last wall slot, re-tiles and makes it the
// target; with selectPane it is also focused.
func (w *Wall) join(s *State, pane, now string, selectPane bool) (bool, error) {
	target := s.Ov
	if len(s.Wall) > 0 {
		target = s.Wall[len(s.Wall)-1].ID
	} else if fresh, err := w.Read(); err == nil {
		target = fresh.anchor() // evictions may have brought the idle pane in (ADR-316)
	}
	if _, err := w.T.Run("join-pane", "-d", "-s", pane, "-t", target); err != nil {
		if _, err2 := w.T.Run("join-pane", "-d", "-s", pane, "-t", s.firstSup()); err2 != nil {
			return false, err
		}
	}
	w.T.SetPaneOption(pane, "@role", "wall")
	w.T.SetPaneOption(pane, "@fleet_used", now)
	w.setOpt("@fleet_target", pane)
	logx.For("wall").Info("on wall", "pane", pane, "preset", s.Preset)
	if err := w.Apply(); err != nil {
		return false, err
	}
	if !selectPane {
		return true, nil
	}
	_, err := w.T.Run("select-pane", "-t", pane)
	return true, err
}

// Slots is how many agent panes the current preset holds.
func (w *Wall) Slots() (int, error) {
	s, err := w.Read()
	if err != nil {
		return 0, err
	}
	return s.Slots(), nil
}

func remove(ps []tmux.PaneInfo, id string) []tmux.PaneInfo {
	var out []tmux.PaneInfo
	for _, p := range ps {
		if p.ID != id {
			out = append(out, p)
		}
	}
	return out
}

// swapInto puts an incoming pane into the slot of a pane already on the wall,
// in place: no break-pane/join-pane and no re-layout, so the geometry the user
// was looking at is exactly preserved. The replaced pane lands in the window
// the incoming pane came from, which is renamed after it as in breakOut.
// Focus is not moved: `swap-pane -d` keeps the active pane where it was (if
// the replaced slot had focus, the incoming pane in that slot now has it).
func (w *Wall) swapInto(incoming, slot, now string) (bool, error) {
	if _, err := w.T.Run("swap-pane", "-d", "-s", incoming, "-t", slot); err != nil {
		return false, err
	}
	w.T.SetPaneOption(incoming, "@role", "wall")
	w.T.SetPaneOption(incoming, "@fleet_used", now)
	w.T.SetPaneOption(slot, "@role", "agent")
	w.T.Run("rename-window", "-t", slot, w.agentWindow(slot))
	// The target stays on this slot, now holding the incoming pane, so card
	// after card cycles agents through one slot (DESIGN.md §5e).
	w.setOpt("@fleet_target", incoming)
	logx.For("wall").Info("into the target slot", "pane", incoming, "replaced", slot)
	// The shape is unchanged, but the pane id in that leaf is not: re-apply so
	// @fleet_layout matches reality (with no emphasis this moves nothing).
	if err := w.Apply(); err != nil {
		return false, err
	}
	return true, nil
}

// agentWindow is the window name a pane belongs in when it is off the wall:
// ag-<agent>, or sp-<view> for a side pane (sidepane.Window, ADR-261).
func (w *Wall) agentWindow(pane string) string {
	out, _ := w.T.Run("display-message", "-p", "-t", pane, "#{@fleet_agent}\t#{@fleet_sidepane}")
	name, view, _ := strings.Cut(strings.TrimRight(out, "\r\n"), "\t")
	switch {
	case name != "":
		return "ag-" + name
	case view != "":
		return "sp-" + view
	}
	return "loose"
}

func (w *Wall) breakOut(pane string) {
	name, _ := w.T.Run("display-message", "-p", "-t", pane, "#{@fleet_agent}")
	win := w.agentWindow(pane)
	session, _, _ := strings.Cut(w.Target, ":")
	if _, err := w.Leave(pane, "break-pane", "-d", "-s", pane, "-t", session+":", "-n", win); err == nil {
		w.T.SetPaneOption(pane, "@role", "agent")
		logx.For("wall").Info("off wall", "pane", pane, "agent", name)
	}
	if w.opt("@fleet_target") == pane {
		w.setOpt("@fleet_target", "") // a target off the wall is no target
	}
}

// HideFocused hides the active pane of the main window if it is a wall pane.
// Otherwise it shows a tmux message and does nothing.
func (w *Wall) HideFocused() error {
	out, err := w.T.Run("display-message", "-p", "-t", w.Target, "#{pane_id}\t#{@role}")
	if err != nil {
		return err
	}
	id, role, _ := strings.Cut(out, "\t")
	if role != "wall" {
		w.T.Run("display-message", "M-x: focus a wall pane first (admiral/overview stay)")
		return nil
	}
	return w.Hide(id)
}

// Hide returns a pane to its hidden window.
func (w *Wall) Hide(pane string) error { w.breakOut(pane); return w.Apply() }

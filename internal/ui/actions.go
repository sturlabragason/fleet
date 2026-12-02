package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/wall"
)

// wallReady reports whether the live wall is there, else says so.
func (m *Model) wallReady() bool {
	if !m.be.WallEnabled() {
		m.msg = "live wall needs `fleet up` (TUI must run inside the fleet tmux server)"
		return false
	}
	return true
}

// show puts the selected agent into the ▶ slot, or onto the wall when there
// is no target (the wall decides, DESIGN.md §5e).
func (m *Model) show() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		before, wasOn := be.Target(), be.OnWall()[name]
		ok, err := be.Show(name)
		if err != nil {
			logx.For("ui").Error("show failed", "agent", name, "err", err)
			return infoMsg("show " + name + ": " + err.Error())
		}
		if !ok {
			return infoMsg(wall.FullMsg)
		}
		return shownMsg(be, name, before, wasOn)
	}
}

// shownMsg says what a Show or Next did, from the ▶ agent before it and
// whether the agent was already on the wall: it replaced the ▶ pane, was
// appended, or was already there. When the ▶ pane is pinned the wall places
// the agent by its old rules instead (DESIGN.md §5e) and the cursor stays on
// the pinned agent, so p there unpins it.
func shownMsg(be Backend, name, before string, wasOn bool) wallMsg {
	beforeOn := before != "" && be.OnWall()[before]
	msg := wallMsg{info: wall.ShownMsg(name, before, wasOn, beforeOn), target: name}
	if !wasOn && before != "" && before != name && beforeOn {
		msg.sel = before
	}
	return msg
}

// add puts the selected agent onto the wall as a new pane.
func (m *Model) add() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		wasOn := be.OnWall()[name]
		ok, err := be.Add(name)
		if err != nil {
			logx.For("ui").Error("add failed", "agent", name, "err", err)
			return infoMsg("add " + name + ": " + err.Error())
		}
		if !ok {
			return infoMsg(wall.AddFullMsg)
		}
		if wasOn {
			return wallMsg{info: name + " on wall", target: name}
		}
		return wallMsg{info: name + " added to wall", target: name}
	}
}

// next puts the next (dir=+1) or previous (-1) waiting agent into the ▶ slot
// and moves the cursor to it.
func (m *Model) next(dir int) tea.Cmd {
	be := m.be
	return func() tea.Msg {
		before, on := be.Target(), be.OnWall()
		name, ok, err := be.Next(dir)
		if err != nil {
			logx.For("ui").Error("next waiting failed", "dir", dir, "err", err)
			return infoMsg("next waiting: " + err.Error())
		}
		if name == "" {
			return infoMsg(wall.NothingWaitingMsg)
		}
		if !ok {
			return infoMsg(wall.FullMsg) // cursor and ▶ stay put
		}
		return shownMsg(be, name, before, on[name])
	}
}

// undo swaps the last replace back (u); pressed again it redoes.
func (m *Model) undo() tea.Cmd {
	if !m.wallReady() {
		return nil
	}
	be := m.be
	return func() tea.Msg {
		msg, target, err := be.Undo()
		if err != nil {
			logx.For("ui").Error("undo failed", "err", err)
			return infoMsg("undo: " + err.Error())
		}
		return wallMsg{info: msg, target: target}
	}
}

// pin toggles the pin on the selected agent's pane (p).
func (m *Model) pin() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		on, err := be.TogglePin(name)
		if err != nil {
			logx.For("ui").Error("pin failed", "agent", name, "err", err)
			return infoMsg("pin " + name + ": " + err.Error())
		}
		if on {
			return infoMsg(name + " pinned " + pinMark)
		}
		return infoMsg(name + " unpinned")
	}
}

// preview opens the live preview popup for the selected agent (Space).
func (m *Model) preview() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		if err := be.Preview(name); err != nil {
			logx.For("ui").Error("preview failed", "agent", name, "err", err)
			return infoMsg("preview " + name + ": " + err.Error())
		}
		return nil
	}
}

// menu opens the right-click menu for an agent at overview cell x,y.
func (m *Model) menu(name string, x, y int) tea.Cmd {
	if !m.wallReady() {
		return nil
	}
	be := m.be
	return func() tea.Msg {
		if err := be.Menu(name, x, y); err != nil {
			logx.For("ui").Error("menu failed", "agent", name, "err", err)
			return infoMsg("menu: " + err.Error())
		}
		return nil
	}
}

// syncSupCtx updates the admiral border meter only when it changed.
func (m *Model) syncSupCtx(v [2]string) tea.Cmd {
	if m.ctxSet && v == m.supCtx {
		return nil
	}
	m.supCtx, m.ctxSet = v, true
	be := m.be
	return func() tea.Msg {
		if err := be.SetSupCtx(v[0], v[1]); err != nil {
			logx.For("ui").Warn("set admiral ctx", "err", err)
		}
		return nil
	}
}

// pickOwner is O: hand the selected agent to another admiral. With one
// admiral there is nobody to hand to, which it says.
func (m *Model) pickOwner() tea.Cmd {
	ab, ok := m.be.(AdmiralBackend)
	if !ok || len(m.adms) < 2 {
		m.msg = "only one admiral · fleet admiral add <name>"
		return nil
	}
	if m.sel == "" {
		return nil
	}
	name := m.sel
	return func() tea.Msg {
		if err := ab.PickOwner(name); err != nil {
			logx.For("ui").Error("owner picker", "agent", name, "err", err)
			return infoMsg("hand over: " + err.Error())
		}
		return nil
	}
}

package ui

import (
	"fmt"
	"runtime/debug"

	tea "charm.land/bubbletea/v2"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Update handles messages; panics are logged and swallowed.
func (m *Model) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	m.watch.beatNow()
	prevMsg := m.msg
	defer func() { // runs after the recover below, so it sees its message too
		if m.msg != prevMsg {
			m.msgAt = m.now()
		}
	}()
	defer func() {
		if r := recover(); r != nil {
			logx.For("ui").Error("panic in Update", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			m.msg = fmt.Sprintf("internal error: %v (logged)", r)
			cmd = nil
		}
	}()
	_, m.bg.tickOnly = msg.(bgMsg) // View redraws only the backdrop after a tick
	m.bg.patched = false
	if _, ok := msg.(tea.RawMsg); ok { // a backdrop patch on its way out: nothing else changed
		return m, m.bgLanded()
	}
	if c, ok := extUpdate(m, msg); ok {
		return m, c
	}
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.bg.profile = msg.Profile
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.bg.lastView, m.bg.stale = "", true // Bubble Tea repaints the screen
		m.bg.resized = m.bg.inflight         // a patch still on its way would land on the new frame
		m.reveal()
	case agentsMsg:
		if msg.err != nil {
			m.msg = msg.err.Error()
		}
		m.onWall = msg.onWall
		m.pinned = msg.pinned
		m.teams = msg.teams
		m.target = msg.target
		m.reports = msg.reports
		m.offline = msg.offline
		m.threads = msg.threads
		m.ciWait = msg.ciWait
		m.ctxPct = msg.ctxPct
		m.adms, m.badgeBy = msg.adms, msg.badgeBy
		extApply(m, msg.ext)
		m.setAgents(msg.agents) // tiers need the wall and teams
		m.observe(msg.agents)
		m.applyGauges(msg.gauges)
		var more tea.Cmd
		if m.wv != nil {
			more = m.loadWaits()
		}
		return m, tea.Batch(pollLater(), m.syncSupCtx(msg.supCtx), more, m.applyEvents(msg.events))
	case waitsMsg:
		if m.wv != nil {
			m.wv.set(msg)
		}
	case waitsActedMsg:
		m.waitsActed(msg)
	case pendingMsg:
		m.gotPending(msg)
	case replyMsg:
		return m, m.gotReply(msg)
	case pollMsg:
		m.reloadTheme()
		return m, m.poll()
	case bgMsg:
		ghost := m.ghostTick(msg)
		return m, tea.Batch(ghost, m.bgTick(msg))
	case bootChecksMsg:
		if m.boot != nil {
			m.boot.checks, m.boot.got = msg, true
		}
	case animMsg:
		if !m.still {
			m.tick++
		}
		m.juiceTick()
		m.cardTick()
		m.bootAnim()
		if m.msg != "" && m.now().Sub(m.msgAt) >= msgTTL {
			m.msg = ""
		}
		return m, anim()
	case infoMsg:
		m.msg, m.msgAt = string(msg), m.now()
	case themeSavedMsg:
		m.themeSaved(msg)
	case wallMsg:
		m.msg, m.msgAt = msg.info, m.now()
		if msg.target != "" {
			m.target, m.sel = msg.target, msg.target
			if msg.sel != "" {
				m.sel = msg.sel
			}
			m.saveCursor()
			m.reveal()
		}
	case tea.KeyPressMsg:
		m.touch()
		return m, m.key(msg.String())
	case tea.MouseMsg:
		m.touch() // the pointer is over the overview: hold the order still
		return m, m.mouse(msg)
	}
	return m, nil
}

// mouse handles a click, release or wheel over the overview.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.wv != nil && m.ans == nil {
		return m.waitsMouse(msg)
	}
	if extViewOpen(m) || m.wv != nil || m.ans != nil || m.tp != nil {
		return nil
	}
	if _, click := msg.(tea.MouseClickMsg); click {
		if m.bootSkip() {
			return nil
		}
		if m.dive != nil { // a click ends a running dive at its end state first
			done := m.diveDone()
			return tea.Batch(done, m.mouse(msg))
		}
	}
	ms := msg.Mouse()
	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		step := 0
		switch msg.Button {
		case tea.MouseWheelUp:
			step = -1
		case tea.MouseWheelDown:
			step = 1
		}
		if step == 0 {
			return nil
		}
		if m.help != nil {
			m.help.Scroll(step)
		} else if tv, ok := m.tiers(); ok && ms.Y-m.top() >= tv.g.Top { // over the row area (below the header and cards)
			m.scrollRows(tv, step)
		}
		return nil
	case tea.MouseClickMsg:
		// The menu opens on the right button's release: opened on the press,
		// the release that follows would land outside its items and close it.
		if m.help == nil && msg.Button == tea.MouseRight {
			m.rightDown = true
		}
		return nil
	case tea.MouseReleaseMsg:
		if m.help != nil {
			return nil
		}
		// SGR mouse reports the released button; X10 says none, so a release
		// right after a right press counts too.
		if msg.Button == tea.MouseRight || msg.Button == tea.MouseNone && m.rightDown {
			m.rightDown = false
			if a := m.tileAt(msg); a != "" {
				m.sel = a
				m.saveCursor()
				return m.menu(a, ms.X, ms.Y)
			}
			return nil
		}
		if msg.Button != tea.MouseLeft {
			return nil
		}
		if zone.Get("fold").InBounds(msg) {
			m.toggleFold()
			return nil
		}
		if a := m.tileAt(msg); a != "" {
			m.sel = a
			m.saveCursor()
			return m.show()
		}
	}
	return nil
}

// tileAt is the name of the agent whose tile is under the pointer, or "".
func (m *Model) tileAt(msg tea.MouseMsg) string {
	for _, a := range m.agents {
		if zone.Get("tile-" + a.Name).InBounds(msg) {
			return a.Name
		}
	}
	return ""
}

func (m *Model) setAgents(as []*board.Agent) {
	first := len(m.agents) == 0
	as = m.arrange(as)
	m.agents = as
	m.queuePos = map[string]int{}
	for i, a := range fleet.QueueOrder(as) {
		m.queuePos[a.Name] = i + 1
	}
	if m.index() < 0 && len(as) > 0 && (m.sel != foldSel || !m.hasFold()) {
		m.sel = as[0].Name
	}
	if first { // the cursor restored from ui.json starts in view
		m.reveal()
	}
}

func (m *Model) index() int {
	for i, a := range m.agents {
		if a.Name == m.sel {
			return i
		}
	}
	return -1
}

func (m *Model) cols() int {
	return m.grid().Cols
}

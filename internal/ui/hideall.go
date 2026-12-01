package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/logx"
)

// toggleAll is X, the overview's Alt-X: take every agent pane off the wall,
// or put them back (ADR-67). The admiral and the overview stay.
func (m *Model) toggleAll() tea.Cmd {
	if !m.be.WallEnabled() {
		m.msg, m.msgAt = "X needs fleet up", m.now()
		return nil
	}
	be := m.be
	return func() tea.Msg {
		msg, err := be.ToggleAll()
		if err != nil {
			logx.For("ui").Error("hide all", "err", err)
			return infoMsg("hide all: " + err.Error())
		}
		return infoMsg(msg)
	}
}

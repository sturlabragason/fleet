package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/logx"
)

// QueueBackend is a Backend that can reorder the spawn queue (ADR-269).
// Optional, so test fakes need nothing.
type QueueBackend interface {
	QueueMove(name, place string) error
}

// queueMove moves the selected queued agent to the top ("<") or bottom
// (">") of the spawn queue; the next poll redraws its #n.
func (m *Model) queueMove(k string) tea.Cmd {
	name := m.selName()
	qb, ok := m.be.(QueueBackend)
	if !ok || m.queuePos[name] == 0 {
		m.msg = k + ": " + name + " is not queued"
		return nil
	}
	place := "top"
	if k == ">" {
		place = "bottom"
	}
	return func() tea.Msg {
		if err := qb.QueueMove(name, place); err != nil {
			logx.For("ui").Error("queue move failed", "agent", name, "err", err)
			return infoMsg("queue " + name + ": " + err.Error())
		}
		return infoMsg(name + " to the " + place + " of the queue")
	}
}

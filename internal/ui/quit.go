package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/theme"
)

// quitFor is how long a first q or Ctrl-C waits for the second one that
// quits. One stray key must not kill the overview pane (DESIGN.md §5e).
const quitFor = 3 * time.Second

// QuitHint is the header message a first q or Ctrl-C shows.
const QuitHint = "press q again to quit"

// quit handles q or Ctrl-C. armed is when the previous key asked for a
// second press, zero if the previous key was anything else.
func (m *Model) quit(armed time.Time) tea.Cmd {
	now := m.now()
	if armed.IsZero() || now.Sub(armed) >= quitFor {
		m.quitAt = now
		m.msg, m.msgAt = QuitHint, now
		return nil
	}
	// An open theme picker leaves the tmux chrome on the saved theme.
	if p := m.tp; p != nil && theme.Active().Name != p.orig {
		m.tp = nil
		return tea.Sequence(m.previewTheme(p.orig), tea.Quit)
	}
	return tea.Quit
}

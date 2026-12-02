package ui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// TestQuitNeedsSecondPress: a stray q or Ctrl-C in the overview pane only
// asks for a second press (the user lost the pane to one q); two in a row
// within quitFor quit, and any other key or a late second press starts over.
func TestQuitNeedsSecondPress(t *testing.T) {
	ctrlC := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	q := tea.KeyPressMsg{Code: 'q', Text: "q"}
	j := tea.KeyPressMsg{Code: 'j', Text: "j"}
	for _, tc := range []struct {
		name string
		keys []tea.KeyPressMsg
		wait time.Duration // before the last key
		quit bool
	}{
		{"one q", []tea.KeyPressMsg{q}, 0, false},
		{"one ctrl+c", []tea.KeyPressMsg{ctrlC}, 0, false},
		{"q q", []tea.KeyPressMsg{q, q}, 0, true},
		{"ctrl+c ctrl+c", []tea.KeyPressMsg{ctrlC, ctrlC}, 0, true},
		{"q ctrl+c", []tea.KeyPressMsg{q, ctrlC}, 0, true},
		{"another key between", []tea.KeyPressMsg{q, j, q}, 0, false},
		{"second press too late", []tea.KeyPressMsg{q, q}, quitFor, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1_000, 0)
			m := New(&fakeBE{}, "")
			m.now = func() time.Time { return now }
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			var cmd tea.Cmd
			for i, k := range tc.keys {
				if i == len(tc.keys)-1 {
					now = now.Add(tc.wait)
				}
				_, cmd = m.Update(k)
			}
			quit := cmd != nil && cmd() == tea.Quit()
			if quit != tc.quit {
				t.Fatalf("quit %v, want %v", quit, tc.quit)
			}
			if !tc.quit && m.msg != QuitHint {
				t.Errorf("msg %q, want %q", m.msg, QuitHint)
			}
		})
	}
}

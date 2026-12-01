package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/keys"
)

func newPopup() *popup { return &popup{v: keys.Viewer{View: keys.View{Tmux: true}}} }

func TestPopupKeys(t *testing.T) {
	for _, tc := range []struct {
		k     tea.KeyPressMsg
		quits bool
	}{
		{tea.KeyPressMsg{Code: 'q', Text: "q"}, true},
		{tea.KeyPressMsg{Code: tea.KeyEsc}, true},
		{tea.KeyPressMsg{Code: '?', Text: "?"}, true},
		{tea.KeyPressMsg{Code: tea.KeyDown}, false},
		{tea.KeyPressMsg{Code: '/', Text: "/"}, false},
	} {
		_, cmd := newPopup().Update(tc.k)
		quit := false
		if cmd != nil {
			_, quit = cmd().(tea.QuitMsg)
		}
		if quit != tc.quits {
			t.Errorf("%s: quit %v, want %v", tc.k, quit, tc.quits)
		}
	}
}

func TestPopupSizing(t *testing.T) {
	if v := newPopup().View().Content; v != "" {
		t.Fatalf("before the first WindowSizeMsg the popup should draw nothing, got %q", v)
	}
	m, _ := newPopup().Update(tea.WindowSizeMsg{Width: 40, Height: 5})
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(lines) != 5 || lines[0] != " "+keys.Essentials || !strings.Contains(lines[4], "↓ more") {
		t.Fatalf("small client must show the top and say more is below: %q", lines)
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("line wider than client: %q", l)
		}
	}
}

// Typing / then a word filters the list to the matching rows.
func TestPopupFilter(t *testing.T) {
	m := newPopup()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	for _, r := range "/zoom" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	got := ansi.Strip(m.View().Content)
	if !strings.Contains(got, "Alt-z") || strings.Contains(got, "Alt-s") {
		t.Fatalf("filter zoom:\n%s", got)
	}
}

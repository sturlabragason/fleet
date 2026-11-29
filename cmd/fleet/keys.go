package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/theme"
)

// cmdKeys prints the hotkey list. --markdown prints the DESIGN.md table;
// --popup runs the tiny TUI shown by the tmux Alt-? popup.
func cmdKeys(args []string) error {
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	switch mode {
	case "":
		fmt.Println(keys.Help(0))
	case "--markdown":
		fmt.Print(keys.Markdown())
	case "--popup":
		_, err := newProgram(popup{}).Run()
		return err
	default:
		return fmt.Errorf("usage: fleet keys [--markdown|--popup]")
	}
	return nil
}

// popup renders the styled help list and quits on any key. It draws nothing
// until it knows the client size; a client smaller than the popup cuts the
// bottom and right, never the top.
type popup struct{ w, h int }

// newProgram is tea.NewProgram with the colour profile fleet's panes can
// show (theme.Profile), so a TUI in tmux keeps true colour.
func newProgram(m tea.Model, opts ...tea.ProgramOption) *tea.Program {
	return tea.NewProgram(m, append([]tea.ProgramOption{tea.WithColorProfile(theme.Profile(os.Environ()))}, opts...)...)
}

func (p popup) Init() tea.Cmd { return nil }

func (p popup) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.w, p.h = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return p, tea.Quit
	}
	return p, nil
}

func (p popup) View() tea.View { return screenView(p.draw(), false) }

func (p popup) draw() string {
	if p.w <= 0 || p.h <= 0 {
		return ""
	}
	margin := strings.Repeat(" ", keys.PopupMargin)
	lines := logo.Head(strings.Split(keys.HelpStyled(0), "\n"), p.w-keys.PopupMargin, p.h)
	if len(lines) > p.h {
		lines = lines[:p.h]
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(margin+l, p.w, "")
	}
	return strings.Join(lines, "\n")
}

// screenView is a full-screen popup's frame: the alternate screen, and cell
// mouse reports when it takes the wheel.
func screenView(s string, mouse bool) tea.View {
	v := tea.NewView(s)
	v.AltScreen = true
	if mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

package main

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/keys"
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
		fmt.Println(keys.Help())
	case "--markdown":
		fmt.Print(keys.Markdown())
	case "--popup":
		_, err := newProgram(&popup{v: keys.Viewer{View: keys.Popup}}).Run()
		return err
	default:
		return fmt.Errorf("usage: fleet keys [--markdown|--popup]")
	}
	return nil
}

// popup is the tmux Alt-? help: the tmux keys in the shared viewer, which
// scrolls and filters (/). It draws nothing until it knows the client size.
type popup struct {
	w, h int
	v    keys.Viewer
}

// newProgram is tea.NewProgram with the colour profile fleet's panes can
// show (theme.Profile), so a TUI in tmux keeps true colour.
func newProgram(m tea.Model, opts ...tea.ProgramOption) *tea.Program {
	return tea.NewProgram(m, append([]tea.ProgramOption{tea.WithColorProfile(theme.Profile(os.Environ()))}, opts...)...)
}

func (p *popup) Init() tea.Cmd { return nil }

func (p *popup) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.w, p.h = msg.Width, msg.Height
	case tea.KeyPressMsg:
		if p.v.Key(msg.String()) {
			return p, tea.Quit
		}
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			p.v.Scroll(-1)
		case tea.MouseWheelDown:
			p.v.Scroll(1)
		}
	}
	return p, nil
}

func (p *popup) View() tea.View { return screenView(p.draw(), true) }

func (p *popup) draw() string {
	if p.w <= 0 || p.h <= 0 {
		return ""
	}
	margin := strings.Repeat(" ", keys.PopupMargin)
	lines := p.v.Render(p.w-2*keys.PopupMargin, p.h, keys.Themed())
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

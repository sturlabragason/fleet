package main

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

// The right-click card menu (DESIGN.md §5e) is a popup running `fleet peek
// --menu NAME`, not a tmux display-menu: since tmux 3.8 draws menus in the
// window and lets pane output write over them, a menu over live agent panes
// was blanked out except for the row under the pointer. Popups still clip.

// menuState is what decides which items the right-click menu shows.
type menuState struct {
	onWall, hasTarget, pinned bool
	targetPinned              bool // the ▶ pane is pinned
	multi                     bool // several admirals: offer "Hand to ▸"
}

// cardMenuState reads the menu state for name from the wall.
func cardMenuState(f *fleet.Fleet, w *wall.Wall, name string) menuState {
	target, pins := w.TargetAgent(), w.Pinned()
	return menuState{multi: len(f.AdmiralNames()) > 1, onWall: w.OnWall()[name], hasTarget: target != "",
		pinned: pins[name], targetPinned: pins[target]}
}

// menuItem is one menu row: a separator has no label. args is the tmux
// command it runs; preview items open the live preview instead.
type menuItem struct {
	label, key string
	args       []string
	preview    bool
}

// menuPreviewExit is the menu popup's exit status for Preview: the preview
// is a popup too, and tmux opens only one per client, so the overview opens
// it once the menu has closed.
const menuPreviewExit = 3

// cardMenu is the right-click menu for an agent card. Items that don't apply
// are left out, not greyed. exe is already shell-quoted.
func cardMenu(exe, name string, st menuState) []menuItem {
	// --notify: the result line comes back as a tmux message (focus stays,
	// run-shell output never opens view mode).
	run := func(verb string) []string {
		return []string{"run-shell", "-b", tools.Silent(exe + " wall " + verb + " --notify " + tools.Quote(name))}
	}
	// A pinned ▶ pane is never replaced, so the card goes onto the wall.
	put := "Put in ▶ pane"
	if !st.hasTarget || st.targetPinned {
		put = "Add to wall"
	}
	items := []menuItem{
		{label: put, key: "r", args: run("show --keep-focus")},
		{label: "Add as a new pane", key: "a", args: run("add --keep-focus")},
		{label: "Preview", key: "Space", preview: true},
		{},
	}
	if st.pinned {
		items = append(items, menuItem{label: "Unpin", key: "p", args: run("pin")})
	} else {
		items = append(items, menuItem{label: "Pin", key: "p", args: run("pin")})
	}
	if st.onWall {
		items = append(items, menuItem{label: "Take off the wall", key: "x", args: run("hide")})
	}
	items = append(items, menuItem{},
		menuItem{label: "Hide all panes / show again", key: "X", args: []string{"run-shell", "-b", tools.Silent(exe + " wall toggle-all --notify")}})
	if st.multi {
		items = append(items, menuItem{label: "Hand to ▸", key: "o", args: []string{"run-shell", "-b", tools.Silent(exe + " admiral give " + tools.Quote(name))}})
	}
	return items
}

// menuRow is an item's text without the selection colour, w cells wide:
// the label on the left, the key in brackets on the right, as tmux draws it.
func menuRow(it menuItem, w int) string {
	if it.label == "" {
		return strings.Repeat("─", w)
	}
	left, right := " "+it.label, "("+it.key+") "
	gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

// menuWidth is the inner width the rows need.
func menuWidth(items []menuItem) int {
	w := 0
	for _, it := range items {
		if it.label != "" {
			w = max(w, ansi.StringWidth(menuRow(it, 0)))
		}
	}
	return w
}

// menuPopupArgs opens the menu popup with its top-left corner at client cell
// x,y. -y is the popup's bottom line in tmux, as for display-menu.
func menuPopupArgs(exe, name string, x, y int, items []menuItem) []string {
	w, h := menuWidth(items)+2, len(items)+2
	return []string{"display-popup", "-E", "-b", "rounded", "-T", " " + name + " ",
		"-x", strconv.Itoa(x), "-y", strconv.Itoa(y + h), "-w", strconv.Itoa(w), "-h", strconv.Itoa(h),
		exe + " peek --menu " + tools.Quote(name)}
}

// menuModel is `fleet peek --menu`: one row per item, the pointer or the
// arrows select, a click, Enter or the item's key chooses.
type menuModel struct {
	items  []menuItem
	sel    int // -1: nothing selected
	chosen *menuItem
	w      int
}

func (m *menuModel) Init() tea.Cmd { return nil }

func (m *menuModel) choose(i int) tea.Cmd {
	if i >= 0 && i < len(m.items) && m.items[i].label != "" {
		m.chosen = &m.items[i]
		return tea.Quit
	}
	return nil
}

// step moves the selection by dir, over separators.
func (m *menuModel) step(dir int) {
	n := len(m.items)
	i := m.sel
	if i < 0 && dir < 0 {
		i = 0
	}
	for range n {
		i = (i + dir + n) % n
		if m.items[i].label != "" {
			m.sel = i
			return
		}
	}
}

func (m *menuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w = msg.Width
	case tea.MouseMotionMsg:
		m.sel = -1
		if msg.Y >= 0 && msg.Y < len(m.items) && m.items[msg.Y].label != "" {
			m.sel = msg.Y
		}
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			return m, m.choose(msg.Y)
		}
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	}
	return m, nil
}

func (m *menuModel) key(k string) tea.Cmd {
	switch k {
	case "q", "esc", "ctrl+c":
		return tea.Quit
	case "up", "k", "shift+tab":
		m.step(-1)
	case "down", "j", "tab":
		m.step(1)
	case "enter":
		return m.choose(m.sel)
	}
	for i, it := range m.items {
		if it.label != "" && (k == it.key || k == "space" && it.key == "Space") {
			return m.choose(i)
		}
	}
	return nil
}

func (m *menuModel) View() tea.View {
	v := screenView(m.draw(), false)
	v.MouseMode = tea.MouseModeAllMotion
	return v
}

func (m *menuModel) draw() string {
	w := m.w
	if w <= 0 {
		w = menuWidth(m.items)
	}
	lines := make([]string, len(m.items))
	for i, it := range m.items {
		lines[i] = ansi.Truncate(menuRow(it, w), w, "")
		if i == m.sel {
			lines[i] = "\x1b[7m" + lines[i] + "\x1b[0m"
		}
	}
	return strings.Join(lines, "\n")
}

// cmdPeekMenu runs the right-click menu for an agent (the menu popup's
// command) and then the chosen item.
func cmdPeekMenu(f *fleet.Fleet, name string) error {
	w := wall.New(f.T, fleet.Session)
	m := &menuModel{items: cardMenu(tools.Quote(f.Exe), name, cardMenuState(f, w, name)), sel: -1}
	if _, err := newProgram(m).Run(); err != nil {
		return err
	}
	switch {
	case m.chosen == nil:
		return nil
	case m.chosen.preview:
		return exitCode(menuPreviewExit)
	}
	_, err := f.T.Run(m.chosen.args...)
	return err
}

// menuWantsPreview reports whether the menu popup ended on Preview.
func menuWantsPreview(err error) bool {
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode() == menuPreviewExit
	}
	return false
}

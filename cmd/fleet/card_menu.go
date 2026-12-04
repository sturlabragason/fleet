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

// menuExitBase+i is the menu popup's exit status for item i. The caller
// built the same items and runs the chosen one once the popup has closed:
// tmux opens one popup per client, and Preview and the admiral pickers open
// popups of their own.
const menuExitBase = 10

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
	left, right := " "+it.label, ""
	if it.key != "" {
		right = "(" + it.key + ") "
	}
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

// menuPopupArgs opens a menu popup titled title that runs cmd, which shows
// items through runMenu. Its top-left corner is at client cell x,y (-y is
// the popup's bottom line in tmux, as for display-menu); x < 0 centres it.
func menuPopupArgs(title, cmd string, x, y int, items []menuItem) []string {
	w, h := max(menuWidth(items), ansi.StringWidth(title)+2)+2, len(items)+2 // tmux puts ─ around the title
	a := []string{"display-popup", "-E", "-b", "rounded", "-T", title}
	if x >= 0 {
		a = append(a, "-x", strconv.Itoa(x), "-y", strconv.Itoa(y+h))
	}
	return append(a, "-w", strconv.Itoa(w), "-h", strconv.Itoa(h), cmd)
}

// popupMenu opens the menu popup args shows items in, waits for it and
// runs the chosen item's tmux command. It returns the chosen item, the zero
// item when the popup closed without a choice.
func popupMenu(f *fleet.Fleet, args []string, items []menuItem) (menuItem, error) {
	_, err := f.T.Run(args...)
	i, err := menuChoice(err, len(items))
	if i < 0 {
		return menuItem{}, err
	}
	if len(items[i].args) > 0 {
		_, err = f.T.Run(items[i].args...)
	}
	return items[i], err
}

// menuChoice reads the menu popup's exit: the index of the chosen item, -1
// when it closed without one, or the popup's own error.
func menuChoice(err error, n int) (int, error) {
	if err == nil {
		return -1, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		if i := ee.ExitCode() - menuExitBase; i >= 0 && i < n {
			return i, nil
		}
	}
	return -1, err
}

// runMenu is the popup's side: it shows items and exits with the status
// that names the chosen one (0 when none was).
func runMenu(items []menuItem) error {
	m := &menuModel{items: items, sel: -1, chosen: -1}
	if _, err := newProgram(m).Run(); err != nil {
		return err
	}
	if m.chosen < 0 {
		return nil
	}
	return exitCode(menuExitBase + m.chosen)
}

// menuModel is the menu popup's program: one row per item, the pointer or the
// arrows select, a click, Enter or the item's key chooses.
type menuModel struct {
	items  []menuItem
	sel    int // -1: nothing selected
	chosen int // index of the chosen item, -1 for none
	w      int
}

func (m *menuModel) Init() tea.Cmd { return nil }

func (m *menuModel) choose(i int) tea.Cmd {
	if i >= 0 && i < len(m.items) && m.items[i].label != "" {
		m.chosen = i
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

// cmdPeekMenu is the right-click menu popup's command for an agent.
func cmdPeekMenu(f *fleet.Fleet, name string) error {
	w := wall.New(f.T, fleet.Session)
	return runMenu(cardMenu(tools.Quote(f.Exe), name, cardMenuState(f, w, name)))
}

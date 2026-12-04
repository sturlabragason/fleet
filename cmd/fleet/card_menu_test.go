package main

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func menuLabels(items []menuItem) (names, keys []string) {
	for _, it := range items {
		if it.label == "" {
			names = append(names, "-")
			continue
		}
		names, keys = append(names, it.label), append(keys, it.key)
	}
	return names, keys
}

func TestCardMenu(t *testing.T) {
	cases := []struct {
		st   menuState
		want string
	}{
		{menuState{onWall: true, hasTarget: true}, "Put in ▶ pane,Add as a new pane,Preview,-,Pin,Take off the wall,-,Hide all panes / show again"},
		{menuState{onWall: false, hasTarget: true}, "Put in ▶ pane,Add as a new pane,Preview,-,Pin,-,Hide all panes / show again"},
		{menuState{onWall: true, hasTarget: false, pinned: true}, "Add to wall,Add as a new pane,Preview,-,Unpin,Take off the wall,-,Hide all panes / show again"},
		{menuState{}, "Add to wall,Add as a new pane,Preview,-,Pin,-,Hide all panes / show again"},
		// A pinned ▶ pane is never replaced: the card goes onto the wall.
		{menuState{onWall: false, hasTarget: true, targetPinned: true}, "Add to wall,Add as a new pane,Preview,-,Pin,-,Hide all panes / show again"},
	}
	for _, c := range cases {
		names, keys := menuLabels(cardMenu("'/usr/bin/fleet'", "bravo", c.st))
		if got := strings.Join(names, ","); got != c.want {
			t.Errorf("%+v: items %s, want %s", c.st, got, c.want)
		}
		if keys[0] != "r" || keys[1] != "a" || keys[2] != "Space" || keys[3] != "p" {
			t.Errorf("keys %v", keys)
		}
	}
	var all []string
	for _, it := range cardMenu("'/usr/bin/fleet'", "bravo", menuState{onWall: true, hasTarget: true}) {
		all = append(all, strings.Join(it.args, " "))
	}
	got := strings.Join(all, "\n")
	for _, want := range []string{
		"run-shell -b '/usr/bin/fleet' wall show --keep-focus --notify bravo >/dev/null 2>&1 || true",
		"run-shell -b '/usr/bin/fleet' wall add --keep-focus --notify bravo >/dev/null 2>&1 || true",
		"run-shell -b '/usr/bin/fleet' wall pin --notify bravo >/dev/null 2>&1 || true",
		"run-shell -b '/usr/bin/fleet' wall hide --notify bravo >/dev/null 2>&1 || true",
		"run-shell -b '/usr/bin/fleet' wall toggle-all --notify >/dev/null 2>&1 || true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("menu lacks %q:\n%s", want, got)
		}
	}
}

// The menu is a popup (tmux 3.8 lets pane output overwrite a display-menu)
// sized to its rows, with its top on the pointer row.
func TestMenuPopupArgs(t *testing.T) {
	items := cardMenu("'/usr/bin/fleet'", "bravo", menuState{onWall: true, hasTarget: true})
	args := menuPopupArgs(" bravo ", "'/usr/bin/fleet' peek --menu bravo", 10, 5, items)
	want := "display-popup -E -b rounded -T  bravo  -x 10 -y 15 -w 35 -h 10 '/usr/bin/fleet' peek --menu bravo"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("args\n%s\nwant\n%s", got, want)
	}
	// The admiral pickers: centred, wide enough for the title, no key past 9.
	picks := []menuItem{{label: "main", key: digitKey(0)}, {label: "ops", key: digitKey(9)}}
	args = menuPopupArgs(" reset which admiral? ", "fleet admiral act reset --menu", -1, 0, picks)
	want = "display-popup -E -b rounded -T  reset which admiral?  -w 26 -h 4 fleet admiral act reset --menu"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("picker args\n%s\nwant\n%s", got, want)
	}
	if got := menuRow(picks[1], 8); got != " ops    " {
		t.Errorf("keyless row %q", got)
	}
	for _, it := range items {
		if w := ansi.StringWidth(menuRow(it, 33)); w != 33 {
			t.Errorf("row %q is %d wide, want 33", it.label, w)
		}
	}
}

func TestMenuModel(t *testing.T) {
	items := cardMenu("x", "bravo", menuState{onWall: true, hasTarget: true})
	cases := []struct {
		name string
		msgs []tea.Msg
		want string // chosen label, "" for closed without a choice
	}{
		{"key", []tea.Msg{tea.KeyPressMsg{Code: 'p', Text: "p"}}, "Pin"},
		{"space previews", []tea.Msg{tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}}, "Preview"},
		{"capital X", []tea.Msg{tea.KeyPressMsg{Code: 'X', Text: "X"}}, "Hide all panes / show again"},
		{"esc", []tea.Msg{tea.KeyPressMsg{Code: tea.KeyEsc}}, ""},
		{"click", []tea.Msg{tea.MouseClickMsg{Y: 1, Button: tea.MouseLeft}}, "Add as a new pane"},
		{"click on a separator", []tea.Msg{tea.MouseClickMsg{Y: 3, Button: tea.MouseLeft}, tea.KeyPressMsg{Code: tea.KeyEsc}}, ""},
		{"arrows skip separators", []tea.Msg{tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyEnter}}, "Pin"},
		{"up wraps to the last", []tea.Msg{tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyEnter}}, "Hide all panes / show again"},
		{"hover then enter", []tea.Msg{tea.MouseMotionMsg{Y: 5}, tea.KeyPressMsg{Code: tea.KeyEnter}}, "Take off the wall"},
	}
	for _, c := range cases {
		m := &menuModel{items: items, sel: -1, chosen: -1}
		quit := false
		for _, msg := range c.msgs {
			if _, cmd := m.Update(msg); cmd != nil {
				quit = true
			}
		}
		got := ""
		if m.chosen >= 0 {
			got = items[m.chosen].label
		}
		if !quit || got != c.want {
			t.Errorf("%s: quit=%v chosen %q, want %q", c.name, quit, got, c.want)
		}
	}
	m := &menuModel{items: items, sel: 1}
	m.Update(tea.WindowSizeMsg{Width: 33, Height: 8})
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != len(items) || !strings.HasPrefix(lines[1], "\x1b[7m") || strings.Contains(lines[0], "\x1b[7m") {
		t.Errorf("want one row per item, the selected one reversed: %q", lines)
	}
	if got := ansi.Strip(lines[2]); got != " Preview"+strings.Repeat(" ", 17)+"(Space) " {
		t.Errorf("preview row %q", got)
	}
}

// The popup exits with menuExitBase+i for item i; the caller runs it.
func TestMenuChoice(t *testing.T) {
	cases := []struct {
		err     error
		want    int
		wantErr bool
	}{
		{nil, -1, false},
		{fmtWrap(exec.Command("sh", "-c", "exit 12").Run()), 2, false},
		{exec.Command("sh", "-c", "exit 1").Run(), -1, true},
		{exec.Command("sh", "-c", "exit 15").Run(), -1, true}, // past the last item
	}
	for _, c := range cases {
		i, err := menuChoice(c.err, 4)
		if i != c.want || (err != nil) != c.wantErr {
			t.Errorf("%v: got %d, %v; want %d", c.err, i, err, c.want)
		}
	}
}

func fmtWrap(err error) error { return errors.Join(errors.New("tmux display-popup"), err) }

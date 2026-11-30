package acphost

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/acp"
)

var testCmds = []acp.Command{
	{Name: "compact", Description: "Summarize the conversation"},
	{Name: "context", Description: "Show context usage"},
	{Name: "add-dir", Description: "Add a directory", Input: &acp.CommandInput{Hint: "<path>"}},
	{Name: "autopilot", Description: "Toggle autopilot"},
}

func names(cs []acp.Command) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestMatchCommands(t *testing.T) {
	cases := []struct {
		q    string
		want []string
	}{
		{"", []string{"compact", "context", "add-dir", "autopilot"}},
		{"co", []string{"compact", "context"}},
		{"CON", []string{"context"}},
		{"dir", []string{"add-dir"}},                       // contains, not prefix
		{"a", []string{"add-dir", "autopilot", "compact"}}, // prefix first
		{"zzz", nil},
	}
	exact := []acp.Command{{Name: "task-notes"}, {Name: "task"}}
	if got := names(matchCommands(exact, "Task")); !slices.Equal(got, []string{"task", "task-notes"}) {
		t.Errorf("exact name not first: %v", got)
	}
	for _, c := range cases {
		if got := names(matchCommands(testCmds, c.q)); !slices.Equal(got, c.want) {
			t.Errorf("matchCommands(%q) = %v, want %v", c.q, got, c.want)
		}
	}
}

func TestSlashWord(t *testing.T) {
	cases := []struct {
		in     string
		q      string
		end    int
		wantOK bool
	}{
		{"/co|", "co", 3, true},
		{"/|", "", 1, true},
		{"/c|o rest", "co", 3, true},
		{"|/co", "", 0, false},    // cursor before the slash
		{"/co x|", "", 0, false},  // past the word
		{"hi /co|", "", 0, false}, // not at the start
		{"|", "", 0, false},
	}
	for _, c := range cases {
		q, end, ok := ed(c.in).slashWord()
		if q != c.q || end != c.end || ok != c.wantOK {
			t.Errorf("slashWord(%q) = %q %d %v, want %q %d %v", c.in, q, end, ok, c.q, c.end, c.wantOK)
		}
	}
	e := ed("/co|")
	e.hist = []histEntry{{buf: []rune("/co")}} // a line shown from history
	if _, _, ok := e.slashWord(); ok {
		t.Error("menu opened on a history line")
	}
}

// TestMenuKeys runs key sequences on the menu: d is Up/Down, t Tab,
// e Enter, x Esc, other runes are typed.
func TestMenuKeys(t *testing.T) {
	cases := []struct {
		in, keys string
		want     string // the box after the keys
		used     bool   // the last key was the menu's
		open     bool   // the menu lists something after the keys
	}{
		{"/co|", "t", "/compact |", true, false},
		{"/co|", "Dt", "/context |", true, false},
		{"/co|", "DDt", "/compact |", true, false}, // wraps
		{"/co|", "Ut", "/context |", true, false},
		{"/co|", "e", "/compact |", false, false}, // no input: Enter goes on to send
		{"/add|", "e", "/add-dir |", true, false}, // takes input: Enter waits for it
		{"/c|o rest", "t", "/compact |rest", true, false},
		{"/co|", "x", "/co|", true, false},
		{"/co|", "xx", "/co|", false, false}, // closed: Esc is the pane's again
		{"/co|", "xm", "/com|", false, true}, // typing opens it again
		{"/zz|", "t", "/zz|", false, false},
		{"/co x|", "t", "/co x|", false, false},
	}
	for _, c := range cases {
		m := &cmdMenu{cmds: testCmds}
		e := ed(c.in)
		var used bool
		for _, k := range c.keys {
			switch k {
			case 'D':
				used = m.move(e, 1)
			case 'U':
				used = m.move(e, -1)
			case 't':
				used = m.complete(e, false)
			case 'e':
				used = m.complete(e, true)
			case 'x':
				used = m.close(e)
			default:
				e.insert(k)
				used = false
			}
		}
		ms, _ := m.matches(e)
		if e.String() != c.want || used != c.used || (len(ms) > 0) != c.open {
			t.Errorf("%q + %q = %q used %v open %v, want %q %v %v", c.in, c.keys, e.String(), used, len(ms) > 0, c.want, c.used, c.open)
		}
	}
}

func TestSetCommandsCleans(t *testing.T) {
	v := newView(io.Discard, func() (int, int) { return 60, 20 }, 0, "a1", "")
	v.setCommands([]acp.Command{
		{Name: "/plan", Description: "Make a plan\nsecond line"},
		{Name: "two words"},
		{Name: ""},
		{Name: "goal", Input: &acp.CommandInput{Hint: "what\x1b[31m"}},
	})
	got := v.menu.cmds
	if len(got) != 2 || got[0].Name != "plan" || got[0].Description != "Make a plan" || got[1].Input.Hint != "what[31m" {
		t.Fatalf("cmds = %+v", got)
	}
}

func TestMenuDraws(t *testing.T) {
	v := newView(io.Discard, func() (int, int) { return 60, 20 }, 0, "a1", "")
	v.menu.cmds = testCmds
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ed.insert([]rune("/co")...)
	rows, _, _ := v.frame(60, 20)
	f := strings.Join(rows, "\n")
	for _, want := range []string{" › /compact  Summarize the conversation", "   /context  Show context usage", "Tab/Enter complete", "› /co"} {
		if !strings.Contains(f, want) {
			t.Errorf("frame lacks %q:\n%s", want, f)
		}
	}
	if strings.Contains(f, "add-dir") {
		t.Errorf("unmatched command drawn:\n%s", f)
	}
	v.ed.clear()
	rows, _, _ = v.frame(60, 20)
	if f := strings.Join(rows, "\n"); strings.Contains(f, "compact") || v.menu.shown {
		t.Errorf("menu drawn for an empty box:\n%s", f)
	}
}

// Keys pass the menu by when the last frame did not draw it.
func TestMenuKeysNeedDrawnMenu(t *testing.T) {
	v := newView(io.Discard, func() (int, int) { return 60, 6 }, 0, "a1", "")
	v.menu.cmds = testCmds
	v.ed.insert([]rune("/co")...)
	v.mu.Lock()
	v.frame(60, 6) // too small for the menu
	v.mu.Unlock()
	if v.menuComplete(true) || v.menuMove(1) || v.menuClose() || v.ed.text() != "/co" {
		t.Fatalf("hidden menu took a key; box %q", v.ed.text())
	}
}

// The pane sends a completed command as a plain prompt (ADR-230).
func TestKeysSlashCommand(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	r := startRig(t, Config{In: pr, Keys: true, Size: func() (int, int) { return 60, 20 }}, acp.AgentCapabilities{})
	r.waitStatus("idle")
	r.conn.h.SessionUpdate(acp.SessionNotification{Update: acp.SessionUpdate{Kind: acp.UpdateCommands, AvailableCommands: testCmds}})
	if _, err := io.WriteString(pw, "/comp"); err != nil {
		t.Fatal(err)
	}
	r.waitFor(func() bool { return strings.Contains(lastFrame(r.out.String()), "Summarize the conversation") }, "menu")
	if _, err := io.WriteString(pw, "\r"); err != nil {
		t.Fatal(err)
	}
	r.waitFor(func() bool { return slices.Contains(r.conn.Calls(), "prompt /compact") }, "command sent")
	r.conn.turns <- func(handler) acp.StopReason { return acp.StopEndTurn }
	r.waitStatus("idle")
}

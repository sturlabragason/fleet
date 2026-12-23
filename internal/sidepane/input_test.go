package sidepane

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/browser"
)

func TestParseEvents(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []event
	}{
		{"jk\r\x03", []event{{kind: evDown, key: 'j'}, {kind: evUp, key: 'k'}, {kind: evEnter}, {kind: evQuit}}},
		{"\x1b[A\x1b[B\x1bOB", []event{{kind: evUp}, {kind: evDown}, {kind: evDown}}},
		{"\x1b[3~\x7fx", []event{{kind: evKey, key: DelKey}, {kind: evKey, key: DelKey}, {kind: evKey, key: 'x'}}},
		{"\x1b[<0;12;5M\x1b[<0;12;5m", []event{{kind: evClick, x: 11, y: 4}}},
		{"\x1b[<2;1;3M\x1b[<64;1;3M", nil}, // right button, wheel
		{"\x1b[<0;1;", nil},                // cut short
		{"x\x1b[C\x1bOD\x1bsq", []event{{kind: evKey, key: 'x'}, {kind: evKey, key: 'q'}}}, // arrows and Alt-s dropped whole
		{"\x1b", []event{{kind: evClear}}},                                                 // a lone Esc
		{"\x1b[5~\x1b[6~", []event{{kind: evPgUp}, {kind: evPgDn}}},
	} {
		if got := parseEvents([]byte(tc.in)); !slices.Equal(got, tc.want) {
			t.Errorf("parseEvents(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// A click maps to a row's target by its screen line; rows with a target end
// in ↗, the selected one starts with ›, and the hint takes the last line.
func TestFrameTargets(t *testing.T) {
	detect = nil
	v := View{Name: "t", Title: "T", Rows: func(context.Context, Req) ([]Row, error) {
		return []Row{{Text: "▸ todos", Target: "agent:a1"}, {Text: "  • plain"}, {Text: "  • reply page", Target: "page:reply"}}, nil
	}}
	sc := Frame(t.Context(), v, Config{Every: 2e9}, t.TempDir(), now, 40, 10, UI{Sel: 1, Hint: "agent a9 is gone"})
	if !slices.Equal(sc.Targets, []string{"agent:a1", "page:reply"}) {
		t.Fatalf("targets %v", sc.Targets)
	}
	for y, want := range []int{-1, 0, -1, 1, -1} {
		if i, ok := sc.At(y); (ok && i != want) || ok != (want >= 0) {
			t.Errorf("At(%d) = %d %v, want %d", y, i, ok, want)
		}
	}
	lines := strings.Split(ansi.Strip(sc.Text), "\n")
	if want := []string{"▸ todos ↗", "  • plain", "› • reply page ↗", "agent a9 is gone"}; !slices.Equal(lines[1:], want) {
		t.Errorf("lines %q, want %q", lines[1:], want)
	}
}

// A call alone keeps the body; a screen share or `fleet present on` hides it.
func TestFramePresenting(t *testing.T) {
	t.Cleanup(func() { detect = nil })
	v := View{Name: "t", Title: "T", Rows: func(context.Context, Req) ([]Row, error) {
		return []Row{{Text: "• my todo"}}, nil
	}}
	for _, tc := range []struct {
		name, signal string
		manual, hide bool
	}{
		{"call", "call (teams-for-linux)", false, false},
		{"screen share", "screen share (gnome-shell-screencast)", false, true},
		{"present on during a call", "call (zoom)", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detect = func(context.Context) string { return tc.signal }
			home := t.TempDir()
			if tc.manual {
				if err := browser.SetPresent(home, true); err != nil {
					t.Fatal(err)
				}
			}
			txt := ansi.Strip(Frame(t.Context(), v, Config{Every: 2e9}, home, now, 40, 10, UI{Sel: -1}).Text)
			if hidden := !strings.Contains(txt, "my todo"); hidden != tc.hide {
				t.Errorf("hidden = %v, want %v: %q", hidden, tc.hide, txt)
			}
		})
	}
}

// A click activates the clicked row's target and selects it; j/k move the
// selection within the targets and Enter activates it.
func TestSessionHandle(t *testing.T) {
	var got []string
	s := session{ui: UI{Sel: -1}, done: make(chan string, 1), act: func(_ context.Context, target string) (string, error) {
		got = append(got, target)
		return "ok", nil
	}}
	s.screen = Screen{Line: []int{-1, 0, -1, 1}, Targets: []string{"agent:a", "url:https://x.test"}}
	s.handle(t.Context(), event{kind: evClick, y: 2})
	if s.busy || s.ui.Sel != -1 {
		t.Fatalf("a click on a plain row did something: %+v", s.ui)
	}
	s.handle(t.Context(), event{kind: evClick, y: 3})
	if msg := <-s.done; msg != "ok" {
		t.Fatalf("note %q", msg)
	}
	s.busy = false // what Run does on the note
	for _, e := range []eventKind{evDown, evDown, evUp, evUp, evUp} {
		s.handle(t.Context(), event{kind: e})
	}
	s.handle(t.Context(), event{kind: evEnter})
	<-s.done
	if !slices.Equal(got, []string{"url:https://x.test", "agent:a"}) || s.ui.Sel != 0 {
		t.Errorf("activated %v, sel %d", got, s.ui.Sel)
	}
}

// A click on a button or a view key activates its target; a click beside
// the button does nothing; Enter with no row selected is the view's '\r' key.
func TestButtonsAndKeys(t *testing.T) {
	detect = nil
	v := View{Name: "t", Title: "T", Keys: map[byte]string{'s': "pomodoro:skip"}, Rows: func(context.Context, Req) ([]Row, error) {
		return []Row{{Text: " ", Buttons: []Button{{Label: "‖ pause", Target: "pomodoro:pause"}, {Label: "» skip", Target: "pomodoro:skip"}}}}, nil
	}}
	var got []string
	s := session{ui: UI{Sel: -1}, keys: v.Keys, done: make(chan string, 1), act: func(_ context.Context, target string) (string, error) {
		got = append(got, target)
		return "ok", nil
	}}
	s.screen = Frame(t.Context(), v, Config{Every: 2e9}, t.TempDir(), now, 40, 10, s.ui)
	if line := ansi.Strip(strings.Split(s.screen.Text, "\n")[1]); line != "  [‖ pause] [» skip]" {
		t.Fatalf("line %q", line)
	}
	s.keys['\r'] = "pomodoro:ready"
	for _, e := range []event{{kind: evClick, x: 1, y: 1}, {kind: evClick, x: 2, y: 1}, {kind: evClick, x: 18, y: 1}, {kind: evKey, key: 's'}, {kind: evKey, key: 'q'}, {kind: evEnter}} {
		s.handle(t.Context(), e)
		if s.busy {
			<-s.done
			s.busy = false
		}
	}
	if want := []string{"pomodoro:pause", "pomodoro:skip", "pomodoro:skip", "pomodoro:ready"}; !slices.Equal(got, want) {
		t.Errorf("activated %v, want %v", got, want)
	}
}

// q and a click on the title's [x] close any side pane, one with no rows
// too; a view that binds q keeps it (ADR-336).
func TestCloseKeyAndButton(t *testing.T) {
	detect = nil
	v := View{Name: "t", Title: "T", Render: func(context.Context, Req) (string, error) { return "body\n", nil }}
	tests := []struct {
		name string
		keys map[byte]string
		ev   event
		want string
	}{
		{"q closes", nil, event{kind: evKey, key: 'q'}, CloseTarget},
		{"click on [x] closes", nil, event{kind: evClick, x: 38, y: 0}, CloseTarget},
		{"a view's own q wins", map[byte]string{'q': "view:q"}, event{kind: evKey, key: 'q'}, "view:q"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			s := session{ui: UI{Sel: -1}, keys: withClose(tt.keys), done: make(chan string, 1), act: func(_ context.Context, target string) (string, error) {
				got = append(got, target)
				return "ok", nil
			}}
			s.screen = Frame(t.Context(), v, Config{Every: 2e9}, t.TempDir(), now, 40, 10, s.ui)
			if title := ansi.Strip(strings.Split(s.screen.Text, "\n")[0]); !strings.HasSuffix(title, "[x]") || ansi.StringWidth(title) != 40 {
				t.Fatalf("title %q, want [x] at the right end of 40 cells", title)
			}
			s.handle(t.Context(), tt.ev)
			if s.busy {
				<-s.done
			}
			if !slices.Equal(got, []string{tt.want}) {
				t.Errorf("activated %v, want %s", got, tt.want)
			}
		})
	}
}

// A selected row's own keys win over the view's; with no row selected, or
// on a row without the key, the view's key runs; Esc drops the selection.
func TestRowKeys(t *testing.T) {
	var got []string
	s := session{ui: UI{Sel: 0}, keys: map[byte]string{'s': "pomodoro:skip"}, done: make(chan string, 1), act: func(_ context.Context, target string) (string, error) {
		got = append(got, target)
		return "ok", nil
	}}
	s.screen = Screen{Line: []int{-1, 0, 1}, Targets: []string{"todo:none", "agent:a"},
		Keys: []map[byte]string{{'s': "todo:start:u1", 'd': "todo:done:u1"}, nil}}
	for _, e := range []event{{kind: evKey, key: 's'}, {kind: evKey, key: 'd'}, {kind: evDown}, {kind: evKey, key: 's'}, {kind: evKey, key: 'd'}, {kind: evClear}, {kind: evKey, key: 's'}} {
		s.handle(t.Context(), e)
		if s.busy {
			<-s.done
			s.busy = false
		}
	}
	if want := []string{"todo:start:u1", "todo:done:u1", "pomodoro:skip", "pomodoro:skip"}; !slices.Equal(got, want) || s.ui.Sel != -1 {
		t.Errorf("activated %v, want %v; sel %d", got, want, s.ui.Sel)
	}
}

// The selection follows its row's ID when a row above it comes or goes
// (a pomodoro phase falls due), picks the nearest of rows sharing the ID,
// and clears when the row is gone.
func TestSelectionFollowsID(t *testing.T) {
	rows := []Row{{Text: "a", Target: "todo:none", ID: "todo:u1"}, {Text: "b", Target: "todo:none", ID: "todo:u2"}, {Text: "b again", Target: "todo:none", ID: "todo:u2"}}
	due := append([]Row{{Text: "ready", Target: "pomodoro:start"}}, rows...)
	for _, tc := range []struct {
		name string
		rows []Row
		ui   UI
		want int
	}{
		{"row above added", due, UI{Sel: 1, SelID: "todo:u2"}, 2},
		{"nearest of two", rows, UI{Sel: 2, SelID: "todo:u2"}, 2},
		{"gone", rows[:1], UI{Sel: 1, SelID: "todo:u2"}, -1},
		{"no ID", rows, UI{Sel: 1}, 1},
	} {
		if got := drawRows(tc.rows, tc.ui, 40).sel; got != tc.want {
			t.Errorf("%s: sel %d, want %d", tc.name, got, tc.want)
		}
	}
}

// An input: target opens a line on the hint row; keys (j, k and space
// too) type into it, Delete takes back a rune, Enter activates the inner
// target with the text, and Esc drops the line unsent.
func TestTyping(t *testing.T) {
	var got []string
	s := session{ui: UI{Sel: -1}, done: make(chan string, 1), act: func(_ context.Context, target string) (string, error) {
		got = append(got, target)
		return "ok", nil
	}}
	s.screen = Screen{Hits: [][]Hit{{{X0: 0, X1: 7, Target: "input:feed:r:c1", Label: "↩ reply"}}}}
	s.handle(t.Context(), event{kind: evClick, x: 1, y: 0})
	for _, e := range parseEvents([]byte("ok jké\x7f\x7fa")) {
		s.handle(t.Context(), e)
	}
	if line := s.typing.line(40); line != "↩ reply › ok ja▏ ⏎ send · esc" {
		t.Errorf("line %q", line)
	}
	s.handle(t.Context(), event{kind: evEnter})
	<-s.done
	s.busy = false
	if want := []string{"feed:r:c1\nok ja"}; !slices.Equal(got, want) || s.typing != nil {
		t.Errorf("activated %q, want %q", got, want)
	}
	if target, text := SplitInput(got[0]); target != "feed:r:c1" || text != "ok ja" {
		t.Errorf("SplitInput = %q, %q", target, text)
	}
	s.activate(t.Context(), "input:feed:r:c1")
	evs := parseEvents([]byte("a\nx"))
	for i, e := range evs {
		s.handle(t.Context(), inBatch(s.typing != nil, e, i < len(evs)-1))
	}
	if len(got) != 1 || string(s.typing.buf) != "a x" {
		t.Errorf("a pasted newline sent the line or ran keys: %q %q", got, s.typing.buf)
	}
	for _, read := range []string{"\x1b[200~b\r", "c\x1b[201~"} { // one paste, two reads
		for _, e := range parseEvents([]byte(read)) {
			s.handle(t.Context(), e)
		}
	}
	if len(got) != 1 || string(s.typing.buf) != "a xb c" || s.paste {
		t.Errorf("a paste split over reads sent the line: %q %q", got, s.typing.buf)
	}
	s.handle(t.Context(), event{kind: evClear})
	s.keys = map[byte]string{'x': "swipe"}
	for _, e := range parseEvents([]byte("\x1b[200~x\r\x1b[201~")) {
		s.handle(t.Context(), e)
	}
	if len(got) != 1 {
		t.Errorf("a paste outside a typed line ran keys: %q", got)
	}
	if len(got) != 1 || s.typing != nil || s.ui.Hint != "not sent" {
		t.Errorf("Esc sent or kept the line: %q %+v", got, s.typing)
	}
}

package sidepane

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestParseEvents(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []event
	}{
		{"jk\r\x03", []event{{kind: evDown}, {kind: evUp}, {kind: evEnter}, {kind: evQuit}}},
		{"\x1b[A\x1b[B\x1bOB", []event{{kind: evUp}, {kind: evDown}, {kind: evDown}}},
		{"\x1b[<0;12;5M\x1b[<0;12;5m", []event{{kind: evClick, x: 11, y: 4}}},
		{"\x1b[<2;1;3M\x1b[<64;1;3M", nil},                                                 // right button, wheel
		{"\x1b[<0;1;", nil},                                                                // cut short
		{"x\x1b[C\x1bOD\x1bsq", []event{{kind: evKey, key: 'x'}, {kind: evKey, key: 'q'}}}, // arrows and Alt-s dropped whole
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
		return []Row{{Text: " ", Buttons: []Button{{"‖ pause", "pomodoro:pause"}, {"» skip", "pomodoro:skip"}}}}, nil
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

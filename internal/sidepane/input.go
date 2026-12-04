package sidepane

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Activate runs a row's target (ADR-287) and returns a one-line note for
// the user; an error is shown the same way.
type Activate func(ctx context.Context, target string) (string, error)

// UI is the interactive state of a view with rows.
type UI struct {
	Sel  int    // the selected target, an index into Screen.Targets; -1 for none
	Hint string // a one-line note on the last line: what the last activation did
}

// Screen is one drawn frame. Line[y] is the index into Targets of screen
// line y's target, -1 for none, so a click maps to a target by its row;
// Hits[y] are the buttons on line y, matched by column first.
type Screen struct {
	Text    string
	Line    []int
	Hits    [][]Hit
	Targets []string
}

// Hit is a button drawn in columns [X0, X1) of its line.
type Hit struct {
	X0, X1 int
	Target string
}

// Button is the target of the button at 0-based column x of line y, if any.
func (s Screen) Button(x, y int) (string, bool) {
	if y < 0 || y >= len(s.Hits) {
		return "", false
	}
	for _, h := range s.Hits[y] {
		if x >= h.X0 && x < h.X1 {
			return h.Target, true
		}
	}
	return "", false
}

// At is the target of 0-based screen line y, if any.
func (s Screen) At(y int) (int, bool) {
	if y < 0 || y >= len(s.Line) || s.Line[y] < 0 {
		return 0, false
	}
	return s.Line[y], true
}

// Mouse reporting: button presses (1000) in SGR form (1006).
const (
	mouseOn  = "\x1b[?1000h\x1b[?1006h"
	mouseOff = "\x1b[?1006l\x1b[?1000l"
)

// hintFor is how long an activation's note stays.
const hintFor = 8 * time.Second

// link is the mark after a row with a target.
const link = " ↗"

func linkWidth(target string) int {
	if target == "" {
		return 0
	}
	return ansi.StringWidth(link)
}

// drawRows draws rows w columns wide: a row with a target ends in ↗ and the
// selected one starts with ›. idx is each line's target index, -1 for none;
// hits are each line's buttons.
func drawRows(rows []Row, sel, w int) (lines []string, idx []int, hits [][]Hit, targets []string) {
	lines, idx, hits = make([]string, len(rows)), make([]int, len(rows)), make([][]Hit, len(rows))
	for i, r := range rows {
		idx[i] = -1
		lines[i], hits[i] = drawButtons(r.Text, r.Buttons)
		if r.Target == "" {
			continue
		}
		idx[i] = len(targets)
		targets = append(targets, r.Target)
		lines[i] = clip(r.Text, max(w-linkWidth(r.Target), 1)) + st.link.Render(link)
		if idx[i] == sel {
			lines[i] = st.link.Render("›") + ansi.TruncateLeft(lines[i], 1, "")
		}
	}
	return lines, idx, hits, targets
}

// drawButtons puts buttons after text, a space apart, and says where each
// one landed.
func drawButtons(text string, bs []Button) (string, []Hit) {
	var hits []Hit
	for _, b := range bs {
		text += " "
		x := ansi.StringWidth(text)
		text += st.button.Render("[" + b.Label + "]")
		hits = append(hits, Hit{X0: x, X1: ansi.StringWidth(text), Target: b.Target})
	}
	return text, hits
}

type eventKind int

const (
	evUp eventKind = iota
	evDown
	evEnter
	evClick
	evKey  // any other printable key, for View.Keys
	evQuit // Ctrl-C: raw mode turns it into a byte, not SIGINT
)

// event is a key or a left click at 0-based screen column x, line y.
type event struct {
	kind eventKind
	x, y int
	key  byte
}

// parseEvents reads the keys and SGR mouse presses in b; anything else is
// dropped.
func parseEvents(b []byte) []event {
	var evs []event
	for len(b) > 0 {
		switch {
		case b[0] == 'j':
			evs = append(evs, event{kind: evDown})
		case b[0] == 'k':
			evs = append(evs, event{kind: evUp})
		case b[0] == '\r' || b[0] == '\n':
			evs = append(evs, event{kind: evEnter})
		case b[0] == 0x03:
			evs = append(evs, event{kind: evQuit})
		case b[0] > ' ' && b[0] < 0x7f:
			evs = append(evs, event{kind: evKey, key: b[0]})
		case bytes.HasPrefix(b, []byte("\x1b[A")), bytes.HasPrefix(b, []byte("\x1bOA")):
			evs, b = append(evs, event{kind: evUp}), b[2:]
		case bytes.HasPrefix(b, []byte("\x1b[B")), bytes.HasPrefix(b, []byte("\x1bOB")):
			evs, b = append(evs, event{kind: evDown}), b[2:]
		case bytes.HasPrefix(b, []byte("\x1b[<")):
			e, n, ok := parseSGRMouse(b)
			if ok {
				evs = append(evs, e)
			}
			b = b[max(n-1, 0):]
		case b[0] == 0x1b:
			b = b[escLen(b)-1:]
		}
		b = b[1:]
	}
	return evs
}

// escLen is how many bytes the escape sequence at the start of b takes, so
// a key nobody handles (an arrow, Alt-x) is dropped whole, not read as keys.
func escLen(b []byte) int {
	if len(b) < 2 {
		return 1
	}
	switch b[1] {
	case 'O':
		return min(3, len(b)) // SS3: ESC O x
	case '[':
	default:
		return 2 // Alt plus a key
	}
	for i := 2; i < len(b); i++ {
		if b[i] >= 0x40 && b[i] <= 0x7e {
			return i + 1
		}
	}
	return len(b)
}

// parseSGRMouse reads "ESC [ < button ; x ; y M|m" at the start of b; ok
// for a left-button press. n is how many bytes it took.
func parseSGRMouse(b []byte) (event, int, bool) {
	end := bytes.IndexAny(b, "Mm")
	if end < 0 {
		return event{}, len(b), false
	}
	f := bytes.Split(b[3:end], []byte(";"))
	if len(f) != 3 || b[end] != 'M' {
		return event{}, end + 1, false
	}
	btn, e1 := strconv.Atoi(string(f[0]))
	x, e2 := strconv.Atoi(string(f[1]))
	y, e3 := strconv.Atoi(string(f[2]))
	if e1 != nil || e2 != nil || e3 != nil || btn != 0 || x < 1 || y < 1 {
		return event{}, end + 1, false
	}
	return event{kind: evClick, x: x - 1, y: y - 1}, end + 1, true
}

// readEvents reads in until it fails, a batch of events per read.
func readEvents(in io.Reader) <-chan []event {
	ch := make(chan []event)
	go func() {
		defer close(ch)
		buf := make([]byte, 256)
		for {
			n, err := in.Read(buf)
			if evs := parseEvents(buf[:n]); len(evs) > 0 {
				ch <- evs
			}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

// session is a running view's interactive state.
type session struct {
	ui     UI
	until  time.Time // when the hint goes
	screen Screen    // the last frame drawn
	act    Activate
	keys   map[byte]string // the view's shortcuts
	done   chan string     // an activation's note
	busy   bool
}

func (s *session) draw(ctx context.Context, out io.Writer, v View, cfg Config, home string, w, h int) {
	now := time.Now()
	if s.ui.Hint != "" && !s.busy && now.After(s.until) {
		s.ui.Hint = ""
	}
	s.screen = Frame(ctx, v, cfg, home, now, w, h, s.ui)
	if n := len(s.screen.Targets); s.ui.Sel >= n {
		s.ui.Sel = n - 1
	}
	// \r\n: the pane's terminal may be raw, with no newline translation.
	fmt.Fprint(out, "\x1b[H\x1b[2J"+crlf(s.screen.Text))
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func (s *session) handle(ctx context.Context, e event) {
	n := len(s.screen.Targets)
	switch e.kind {
	case evUp:
		s.ui.Sel = max(min(s.ui.Sel-1, n-1), 0)
	case evDown:
		s.ui.Sel = min(s.ui.Sel+1, n-1)
	case evEnter:
		if s.ui.Sel >= 0 && s.ui.Sel < n {
			s.activate(ctx, s.screen.Targets[s.ui.Sel])
		} else if t, ok := s.keys['\r']; ok { // Enter with no row selected is the view's
			s.activate(ctx, t)
		}
	case evKey:
		if t, ok := s.keys[e.key]; ok {
			s.activate(ctx, t)
		}
	case evClick:
		if t, ok := s.screen.Button(e.x, e.y); ok {
			s.activate(ctx, t)
		} else if i, ok := s.screen.At(e.y); ok {
			s.ui.Sel = i
			s.activate(ctx, s.screen.Targets[i])
		}
	}
	if n == 0 {
		s.ui.Sel = -1
	}
}

// activate runs target off the draw loop; one at a time.
func (s *session) activate(ctx context.Context, target string) {
	if s.busy {
		s.note("still busy with the last one")
		return
	}
	s.busy, s.ui.Hint = true, "→ "+target+" …"
	go func() {
		msg, err := s.act(ctx, target)
		if err != nil {
			msg = err.Error()
		}
		s.done <- msg
	}()
}

// note shows msg on the hint line for a while.
func (s *session) note(msg string) { s.ui.Hint, s.until = msg, time.Now().Add(hintFor) }

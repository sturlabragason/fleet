package sidepane

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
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
	Sel   int    // the selected target, an index into Screen.Targets; -1 for none
	SelID string // the selected row's ID; when set, it places Sel on each draw
	Hint  string // a one-line note on the last line: what the last activation did
	// Pressed is the target being activated, drawn pressed until it returns.
	Pressed string
}

// Screen is one drawn frame. Line[y] is the index into Targets of screen
// line y's target, -1 for none, so a click maps to a target by its row;
// Hits[y] are the buttons on line y, matched by column first.
type Screen struct {
	Text    string
	Line    []int
	Hits    [][]Hit
	Targets []string
	Keys    []map[byte]string // each target's row keys, alongside Targets
	IDs     []string          // each target's row ID, alongside Targets
	Sel     int               // the selected target as drawn
}

// Hit is a button drawn in columns [X0, X1) of its line.
type Hit struct {
	X0, X1        int
	Target, Label string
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

// RowKey is the target key k activates on the row of target sel, if that
// row has one.
func (s Screen) RowKey(sel int, k byte) (string, bool) {
	if sel < 0 || sel >= len(s.Keys) {
		return "", false
	}
	t, ok := s.Keys[sel][k]
	return t, ok
}

// At is the target of 0-based screen line y, if any.
func (s Screen) At(y int) (int, bool) {
	if y < 0 || y >= len(s.Line) || s.Line[y] < 0 {
		return 0, false
	}
	return s.Line[y], true
}

// Mouse reporting: button presses (1000) in SGR form (1006), and bracketed
// paste (2004) so a paste is text, not keys (typing.go).
const (
	mouseOn  = "\x1b[?1000h\x1b[?1006h\x1b[?2004h"
	mouseOff = "\x1b[?2004l\x1b[?1006l\x1b[?1000l"
)

// hintFor is how long an activation's note stays.
const hintFor = 8 * time.Second

// link is the mark after a row with a target.
const link = " ↗"

func linkWidth(r Row) int {
	if r.Target == "" || r.Target == NoLink || r.Plain {
		return 0
	}
	return ansi.StringWidth(link)
}

// frameRows is drawRows' output: the lines and, per target, what the
// screen keeps.
type frameRows struct {
	lines   []string
	idx     []int   // each line's target index, -1 for none
	hits    [][]Hit // each line's buttons
	targets []string
	keys    []map[byte]string
	ids     []string
	sel     int
}

// drawRows draws rows w columns wide: a row with a target ends in its
// buttons and ↗ (none for NoLink) and the selected one starts with ›. The selection is ui.SelID's
// row when set (none when it is gone), else ui.Sel.
func drawRows(rows []Row, ui UI, w int) frameRows {
	f := frameRows{lines: make([]string, len(rows)), idx: make([]int, len(rows)), hits: make([][]Hit, len(rows))}
	for _, r := range rows {
		if r.Target != "" {
			f.ids = append(f.ids, cmp.Or(r.ID, r.Target))
		}
	}
	f.sel = selIndex(f.ids, ui)
	for i, r := range rows {
		f.idx[i] = -1
		f.lines[i], f.hits[i] = drawButtons(r.Text, r.Buttons, ui.Pressed)
		f.lines[i] += r.Tail
		if r.Target == "" {
			continue
		}
		f.idx[i] = len(f.targets)
		f.targets, f.keys = append(f.targets, r.Target), append(f.keys, r.Keys)
		bw := buttonsWidth(r.Buttons) + ansi.StringWidth(r.Tail) // a target row keeps its buttons; the text gives way
		f.lines[i], f.hits[i] = drawButtons(clip(r.Text, max(w-linkWidth(r)-bw, 1)), r.Buttons, ui.Pressed)
		f.lines[i] += r.Tail
		if linkWidth(r) > 0 {
			f.lines[i] += st.link.Render(link)
		}
		if f.idx[i] == f.sel {
			f.lines[i] = st.link.Render("›") + ansi.TruncateLeft(f.lines[i], 1, "")
		}
	}
	return f
}

// selIndex places the selection: ui.SelID's row, the one nearest ui.Sel
// when several share the ID (a todo is also the ✦ next row), -1 when it is
// gone; ui.Sel without an ID.
func selIndex(ids []string, ui UI) int {
	if ui.SelID == "" {
		return ui.Sel
	}
	sel := -1
	for i, id := range ids {
		if id == ui.SelID && (sel < 0 || abs(i-ui.Sel) < abs(sel-ui.Sel)) {
			sel = i
		}
	}
	return sel
}

func abs(n int) int { return max(n, -n) }

// drawButtons puts buttons after text, a space apart, and says where each
// one landed. A button that is On, or whose target is pressed, is drawn
// pressed.
func drawButtons(text string, bs []Button, pressed string) (string, []Hit) {
	var hits []Hit
	for _, b := range bs {
		text += " "
		x := ansi.StringWidth(text)
		s := st.button
		if b.On || (pressed != "" && b.Target == pressed) {
			s = st.pressed
		}
		text += s.Render("[" + b.Label + "]")
		hits = append(hits, Hit{X0: x, X1: ansi.StringWidth(text), Target: b.Target, Label: b.Label})
	}
	return text, hits
}

type eventKind int

const (
	evUp eventKind = iota
	evDown
	evEnter
	evClick
	evKey   // any other printable key, for Row.Keys and View.Keys
	evClear // a lone Esc: drop the selection
	evQuit  // Ctrl-C: raw mode turns it into a byte, not SIGINT
	evPaste // a bracketed paste starts (key 1) or ends (key 0)
	evPgUp
	evPgDn
)

// DelKey is the key Delete and Backspace send to Row.Keys and View.Keys.
const DelKey = 0x7f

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
		case b[0] == 'j': // key kept: it is a letter while the user types (typing.go)
			evs = append(evs, event{kind: evDown, key: 'j'})
		case b[0] == 'k':
			evs = append(evs, event{kind: evUp, key: 'k'})
		case b[0] == '\r' || b[0] == '\n':
			evs = append(evs, event{kind: evEnter})
		case b[0] == 0x03:
			evs = append(evs, event{kind: evQuit})
		case b[0] == DelKey || b[0] == '\b':
			evs = append(evs, event{kind: evKey, key: DelKey})
		case bytes.HasPrefix(b, []byte("\x1b[3~")):
			evs, b = append(evs, event{kind: evKey, key: DelKey}), b[3:]
		case b[0] >= ' ' && b[0] < 0x7f, b[0] >= 0x80: // UTF-8 bytes and space only matter while typing
			evs = append(evs, event{kind: evKey, key: b[0]})
		case bytes.HasPrefix(b, []byte("\x1b[A")), bytes.HasPrefix(b, []byte("\x1bOA")):
			evs, b = append(evs, event{kind: evUp}), b[2:]
		case bytes.HasPrefix(b, []byte("\x1b[B")), bytes.HasPrefix(b, []byte("\x1bOB")):
			evs, b = append(evs, event{kind: evDown}), b[2:]
		case bytes.HasPrefix(b, []byte("\x1b[5~")), bytes.HasPrefix(b, []byte("\x1b[6~")):
			evs, b = append(evs, event{kind: evPgUp + eventKind(b[2]-'5')}), b[3:]
		case bytes.HasPrefix(b, []byte("\x1b[200~")), bytes.HasPrefix(b, []byte("\x1b[201~")):
			evs, b = append(evs, event{kind: evPaste, key: 1 - (b[4] - '0')}), b[5:]
		case bytes.HasPrefix(b, []byte("\x1b[<")):
			e, n, ok := parseSGRMouse(b)
			if ok {
				evs = append(evs, e)
			}
			b = b[max(n-1, 0):]
		case len(b) == 1 && b[0] == 0x1b: // Esc on its own; a sequence comes in one read
			evs = append(evs, event{kind: evClear})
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
	typing *typing // the line the user types for an InputTarget, nil when not typing
	paste  bool    // inside a bracketed paste: its keys are text, never commands
	page   int     // how many rows PgUp and PgDn move: the last frame's body
	stale  bool    // a fold changed the rows: draw before the next event
}

func (s *session) draw(ctx context.Context, out io.Writer, v View, cfg Config, home string, w, h int) {
	now := time.Now()
	if s.ui.Hint != "" && !s.busy && now.After(s.until) {
		s.ui.Hint = ""
	}
	if s.typing != nil {
		s.ui.Hint = s.typing.line(w)
	}
	s.screen, s.page, s.stale = Frame(ctx, v, cfg, home, now, w, h, s.ui), max(h-3, 1), false
	s.ui.Sel = min(s.screen.Sel, len(s.screen.Targets)-1)
	s.ui.SelID = s.screen.id(s.ui.Sel)
	// \r\n: the pane's terminal may be raw, with no newline translation.
	fmt.Fprint(out, "\x1b[H\x1b[2J"+crlf(s.screen.Text))
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func (s *session) handle(ctx context.Context, e event) {
	if e = s.pasted(e); s.typing != nil && s.typeKey(ctx, e) || s.paste {
		return
	}
	n := len(s.screen.Targets)
	switch e.kind {
	case evUp:
		s.ui.Sel = max(min(s.ui.Sel-1, n-1), 0)
	case evDown:
		s.ui.Sel = min(s.ui.Sel+1, n-1)
	case evPgUp:
		s.ui.Sel = max(min(s.ui.Sel-max(s.page, 1), n-1), 0)
	case evPgDn:
		s.ui.Sel = min(max(s.ui.Sel, 0)+max(s.page, 1), n-1)
	case evEnter:
		if s.ui.Sel >= 0 && s.ui.Sel < n {
			s.activate(ctx, s.screen.Targets[s.ui.Sel])
		} else if t, ok := s.keys['\r']; ok { // Enter with no row selected is the view's
			s.activate(ctx, t)
		}
	case evKey:
		if t, ok := s.screen.RowKey(s.ui.Sel, e.key); ok {
			s.activate(ctx, t)
		} else if t, ok := s.keys[e.key]; ok {
			s.activate(ctx, t)
		}
	case evClear:
		s.ui.Sel = -1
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
	s.ui.SelID = s.screen.id(s.ui.Sel)
}

// id is target i's row ID, "" for none.
func (s Screen) id(i int) string {
	if i < 0 || i >= len(s.IDs) {
		return ""
	}
	return s.IDs[i]
}

// activate runs target off the draw loop; one at a time.
func (s *session) activate(ctx context.Context, target string) {
	if id, ok := foldTree(target); ok { // a fold is the pane's own, at once
		if i := slices.Index(s.screen.IDs, id); id != "" && i >= 0 {
			s.ui.Sel = i
		}
		s.stale = true
		return
	}
	if s.busy {
		s.note("still busy with the last one")
		return
	}
	if inner, ok := strings.CutPrefix(target, InputTarget); ok {
		label := s.screen.label(target)
		if label == target { // a key, with no button on screen
			label = "type"
		}
		s.typing = &typing{target: inner, label: label}
		return
	}
	s.busy, s.ui.Pressed, s.ui.Hint = true, target, "… "+s.screen.label(target)
	go func() {
		msg, err := s.act(ctx, target)
		if err != nil {
			msg = err.Error()
		}
		s.done <- msg
	}()
}

// label is what the user pressed to activate target: its button's label,
// else the target itself.
func (s Screen) label(target string) string {
	for _, line := range s.Hits {
		for _, h := range line {
			if h.Target == target {
				return h.Label
			}
		}
	}
	return target
}

// note shows msg on the hint line for a while.
func (s *session) note(msg string) { s.ui.Hint, s.until = msg, time.Now().Add(hintFor) }

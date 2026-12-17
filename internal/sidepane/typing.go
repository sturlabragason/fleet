package sidepane

import (
	"context"
	"strings"
	"unicode/utf8"
)

// InputTarget starts a target that asks the user for a line of text first
// (ADR-345): activating "input:<target>" opens a line on the hint row;
// Enter activates <target> + InputSep + the text, Esc or a click drops it.
const InputTarget = "input:"

// InputSep joins a target and the text typed for it; Enter ends the line,
// so the text never holds it.
const InputSep = "\n"

// SplitInput is a target activated through InputTarget and its text.
func SplitInput(t string) (target, text string) {
	target, text, _ = strings.Cut(t, InputSep)
	return target, text
}

// typing is the line being typed for an InputTarget.
type typing struct {
	target, label string
	buf           []byte
}

// typeKey takes e while the user types; false hands e on (a click, after
// dropping the line).
func (s *session) typeKey(ctx context.Context, e event) bool {
	t := s.typing
	switch {
	case e.kind == evEnter:
		s.typing = nil
		s.activate(ctx, t.target+InputSep+strings.ToValidUTF8(string(t.buf), ""))
	case e.kind == evClear:
		s.typing = nil
		s.note("not sent")
	case e.kind == evClick:
		s.typing = nil
		return false
	case e.key == DelKey:
		_, n := utf8.DecodeLastRune(t.buf)
		t.buf = t.buf[:len(t.buf)-n]
	case e.key != 0:
		t.buf = append(t.buf, e.key)
	}
	return true
}

// line is the typed text on the hint row, w columns: its label, the end of
// the text that fits, a cursor and the keys.
func (t *typing) line(w int) string {
	head, tail := t.label+" › ", "▏ ⏎ send · esc"
	r := []rune(strings.ToValidUTF8(string(t.buf), ""))
	if room := max(w-utf8.RuneCountInString(head+tail), 4); len(r) > room {
		r = append([]rune("…"), r[len(r)-room+1:]...)
	}
	return head + string(r) + tail
}

// pasted is e as the pane takes it during a bracketed paste, which may span
// reads: a newline in the paste joins the typed line as a space, and the
// paste markers only flip s.paste.
func (s *session) pasted(e event) event {
	switch {
	case e.kind == evPaste:
		s.paste = e.key == 1
		return event{kind: evPaste}
	case s.paste && e.kind == evEnter:
		return event{kind: evKey, key: ' '}
	}
	return e
}

// inBatch is e as the typed line takes it when the terminal has no bracketed
// paste: a newline with more keys after it in the same read is pasted text.
func inBatch(typing bool, e event, more bool) event {
	if typing && more && e.kind == evEnter {
		return event{kind: evKey, key: ' '}
	}
	return e
}

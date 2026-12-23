package status

import (
	"regexp"
	"slices"
	"strings"
)

// targetUp is how many non-empty lines above the question target reads
// before it gives up and calls the target cut off.
const targetUp = 40

// needsTarget matches a question that only makes sense with what is shown
// above it ("Do you want to proceed?", "Run this command?"), so a missing
// target means the screen does not show what would be approved.
var needsTarget = regexp.MustCompile(`(?i)\bproceed\b|\b(run|execute) this command\b|\ballow this\b`)

// target fills m.Target with what the prompt approves, read from the lines
// between the prompt box's top and its question (ADR-357): the framed part
// (Claude's ╌ pair, Copilot's inner box) when there is one, else every body
// line. m.Cut is set when that text is not all on screen: the box top
// scrolled off, a line ends in "…", or a question that refers to it has none.
// A prompt with no box top above it has no target unless its question
// refers to one ("proceed", "run this command"); then it is cut.
func (s Set) target(text string, m *Menu) {
	lines := Tail(text, targetUp+2*Window)
	q := anchor(lines, m.Question)
	if q < 0 {
		return
	}
	var body, framed []string
	inFrame, closed := false, false
	k := q - 1
	for ; k >= 0 && k >= q-targetUp; k-- {
		raw := strings.TrimSpace(lines[k])
		if matchAny(s.Transcript, lines[k]) || isRule(raw) || strings.HasPrefix(raw, "╭") || strings.HasPrefix(raw, "┌") {
			closed = true
			break
		}
		c := unbox(raw)
		if c == "" {
			continue
		}
		if decoration(c) {
			// Read bottom-up: a frame's bottom edge comes first.
			switch {
			case strings.ContainsAny(c, "╰└") || (strings.Contains(c, "╌") && !inFrame):
				inFrame = true
			case strings.ContainsAny(c, "╭┌╌"):
				inFrame = false
			}
			continue
		}
		body = append([]string{c}, body...)
		if inFrame {
			framed = append([]string{c}, framed...)
		}
	}
	if len(framed) > 0 {
		body = framed
	}
	refers := needsTarget.MatchString(m.Question)
	if !closed && !refers {
		// No box around the prompt: the lines above are not part of it.
		return
	}
	m.Target = strings.Join(body, "\n")
	m.Cut = !closed || inFrame || (m.Target == "" && refers)
	for _, l := range body {
		if strings.HasSuffix(l, "…") || strings.HasSuffix(l, "...") {
			m.Cut = true
		}
	}
}

// anchor is the bottom-most line holding the question, or with none the
// first option ("1. …") of the bottom-most menu; -1 when neither is found.
func anchor(lines []string, question string) int {
	for i, l := range slices.Backward(lines) {
		c := unbox(l)
		if question != "" && c == question {
			return i
		}
		if question == "" {
			if g := optionRe.FindStringSubmatch(c); g != nil && g[2] == "1" {
				return i
			}
		}
	}
	return -1
}

// unbox strips nested box borders ("│ │ cmd │ │" is "cmd").
func unbox(l string) string {
	for {
		c := clean(l)
		if c == l {
			return c
		}
		l = c
	}
}

// isRule is a full-width rule line, the top edge of Claude's and agy's
// prompt boxes.
func isRule(l string) bool {
	return len([]rune(l)) >= 8 && strings.Trim(l, "─━") == ""
}

// decoration is a line drawn only of box glyphs.
func decoration(l string) bool {
	return strings.Trim(l, "─━╌┄═╭╮╰╯┌┐└┘│ ") == ""
}

// Text is the whole prompt as the user sees it: question, target and
// options, joined with " | ". An answer is bound to this text (ADR-357).
func (m Menu) Text() string {
	var parts []string
	for _, p := range []string{m.Question, m.Target} {
		if p != "" && (len(parts) == 0 || parts[len(parts)-1] != p) {
			parts = append(parts, p)
		}
	}
	return strings.Join(append(parts, m.Options...), " | ")
}

// Approves reports whether picking opt approves: anything but a no, deny,
// reject or cancel.
func Approves(opt string) bool {
	l := strings.ToLower(Label(opt))
	for _, w := range []string{"no", "deny", "reject", "cancel", "don't", "do not"} {
		if strings.HasPrefix(l, w) {
			return false
		}
	}
	return true
}

// Bound reports whether expect names what the menu approves: with a
// target on screen, expect must hold the question and the whole target as
// " | " fields (spacing aside), so a yes given for one command never answers
// another, nor a longer command's yes a shorter one.
func (m Menu) Bound(expect string) bool {
	if m.Target == "" {
		return true
	}
	head := squash(Menu{Question: m.Question, Target: m.Target}.Text())
	e := squash(expect)
	for i := 0; ; {
		j := strings.Index(e[i:], head)
		if j < 0 {
			return false
		}
		at, end := i+j, i+j+len(head)
		if (at == 0 || strings.HasSuffix(e[:at], "| ")) && (end == len(e) || strings.HasPrefix(e[end:], " |")) {
			return true
		}
		i = at + 1
	}
}

// squash lowercases s and folds its whitespace runs to one space.
// A "⏎" (how fleet_ls shows a newline in a target) counts as whitespace,
// and a "|" gets a space each side.
func squash(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("⏎", " ", "|", " | ").Replace(s)), " "))
}

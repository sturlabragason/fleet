package sessions

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DefaultHandoffBudget is the size of a handoff in bytes, about 1000
// tokens, when $FLEET_HANDOFF_BUDGET is not set (ADR-256).
const DefaultHandoffBudget = 4 << 10

// HandoffBudget is $FLEET_HANDOFF_BUDGET in bytes, else DefaultHandoffBudget.
func HandoffBudget() int {
	if v, err := strconv.Atoi(os.Getenv("FLEET_HANDOFF_BUDGET")); err == nil && v > 0 {
		return v
	}
	return DefaultHandoffBudget
}

// Handoff is what fleet tells a fresh session about the one it replaces
// (ADR-256). Request, Instruction and Log are kept whole; Steps fill what is
// left of the budget.
type Handoff struct {
	Request     string // the original request, word for word
	Instruction string // the new instruction, word for word
	State       string // open todos, branch, commit: the top of Recent turns, kept whole
	Steps       []Step // the old session's turns, oldest first, as Steps returns them
	Log         string // where the full transcript or log can be read
	// Tiers keeps decided and ruled-out lines until last when the budget
	// runs out, and ends the text with fleet's own footer: how many turns
	// were kept and replaced, and the transcript path ([handoff] tiers,
	// ADR-327).
	Tiers bool
}

// Text is the handoff in at most budget bytes, in this order: the original
// request, the new instruction, the recent turns (the state first, then
// messages and command outcomes newest first until the budget is spent, one
// line each, no reasoning or raw output), and the full log's path. The
// request, instruction, state and log line are never cut, even past the
// budget.
func (h Handoff) Text(budget int) string {
	var parts []string
	add := func(title, body string) {
		if body = strings.TrimSpace(body); body != "" {
			parts = append(parts, "## "+title+"\n\n"+body)
		}
	}
	add("Original request", h.Request)
	add("New instruction", h.Instruction)
	add("Full log", h.Log)
	const head, sep = "## Recent turns\n\n", "\n\n"
	state := strings.TrimSpace(h.State)
	room := budget - len(strings.Join(parts, sep)) - len(head) - len(state)
	if len(parts) > 0 {
		room -= len(sep)
	}
	if state != "" {
		room--
	}
	steps := slices.DeleteFunc(slices.Clone(h.Steps), func(s Step) bool {
		return s.User != "" && strings.TrimSpace(s.User) == strings.TrimSpace(h.Request)
	})
	var turns, footer string
	if h.Tiers {
		// the footer is never cut: room for it at the widest counts
		room -= len(sep) + len(h.footer(len(steps), len(steps), len(steps)))
		var kept, decided int
		turns, kept, decided = tieredTurns(steps, room)
		footer = h.footer(len(steps), kept, decided)
	} else {
		turns = recentTurns(steps, room)
	}
	if state != "" {
		turns = strings.TrimRight(state+"\n"+turns, "\n")
	}
	if turns != "" {
		at := len(parts)
		if strings.TrimSpace(h.Log) != "" {
			at-- // before the log line, which comes last
		}
		parts = slices.Insert(parts, at, head+turns)
	}
	if footer != "" {
		parts = append(parts, footer)
	}
	return strings.Join(parts, sep)
}

// footer is fleet's own last line of a tiered handoff (ADR-327), never the
// model's: of n turns, kept are in the text, decided of them decided or
// ruled something out, and the rest were replaced by this handoff.
func (h Handoff) footer(n, kept, decided int) string {
	f := fmt.Sprintf("---\nfleet: %d of %d turns kept (%d decided or ruled out), %d replaced by this handoff", kept, n, decided, n-kept)
	if l := strings.TrimSpace(h.Log); l != "" {
		f += "; transcript: " + l
	}
	return f
}

// decisionRe marks a turn that decided or ruled something out: the tier a
// tiered handoff drops last (ADR-327).
var decisionRe = regexp.MustCompile(`(?i)\b(decided|decisions?:|ruled[ -]out|rejected)`)

func isDecision(s Step) bool { return decisionRe.MatchString(s.User) || decisionRe.MatchString(s.Text) }

// tieredTurns is recentTurns with two tiers: decided and ruled-out turns
// fill room first, newest first, then the other turns newest first until
// one does not fit. Lines keep their newest-first order. kept counts the
// turns shown, decided the decision turns among them.
func tieredTurns(steps []Step, room int) (text string, kept, decided int) {
	keep := make([]bool, len(steps))
	used := -1 // the joined length: one "\n" fewer than lines
	take := func(i int) bool {
		l := turnLine(steps[i])
		if used+1+len(l) > room {
			return false
		}
		keep[i], used, kept = true, used+1+len(l), kept+1
		return true
	}
	for i, st := range slices.Backward(steps) {
		if isDecision(st) {
			take(i)
		}
	}
	for i, st := range slices.Backward(steps) {
		if !isDecision(st) && !take(i) {
			break
		}
	}
	// room for the note: drop the oldest other turn, else the oldest decision
	for kept > 0 && kept < len(steps) && used+1+len(leftOut(len(steps)-kept)) > room {
		drop := -1
		for i, st := range steps {
			if keep[i] && !isDecision(st) {
				drop = i
				break
			}
		}
		if drop < 0 {
			drop = slices.Index(keep, true)
		}
		keep[drop], used, kept = false, used-1-len(turnLine(steps[drop])), kept-1
	}
	if kept == 0 {
		return "", 0, 0
	}
	lines := make([]string, 0, kept+1)
	for i, st := range slices.Backward(steps) {
		if keep[i] {
			lines = append(lines, turnLine(st))
			if isDecision(st) {
				decided++
			}
		}
	}
	if kept < len(steps) {
		lines = append(lines, leftOut(len(steps)-kept))
	}
	return strings.Join(lines, "\n"), kept, decided
}

// recentTurns is the newest steps whose lines fit in room bytes, newest
// first, and a note on how many older ones were left out.
func recentTurns(steps []Step, room int) string {
	var lines []string // newest first
	used := -1         // the joined length: one "\n" fewer than lines
	for _, st := range slices.Backward(steps) {
		l := turnLine(st)
		if used+1+len(l) > room {
			break
		}
		lines = append(lines, l)
		used += 1 + len(l)
	}
	left := len(steps) - len(lines)
	for left > 0 && len(lines) > 0 && used+1+len(omitted(left)) > room {
		used -= 1 + len(lines[len(lines)-1])
		lines = lines[:len(lines)-1]
		left++
	}
	if len(lines) == 0 {
		return ""
	}
	if left > 0 {
		lines = append(lines, omitted(left))
	}
	return strings.Join(lines, "\n")
}

// leftOut is omitted for tiered turns, where a left-out turn may be newer
// than a kept decision.
func leftOut(n int) string { return fmt.Sprintf("(%d turns left out: see the full log)", n) }

func omitted(n int) string { return fmt.Sprintf("(%d older turns left out: see the full log)", n) }

// turnLine is one step on one line: a user message, or a call with its
// outcome.
func turnLine(s Step) string {
	if s.User != "" {
		return "- user: " + strconv.Quote(clip(s.User))
	}
	l := "- " + ToolName(s.Tool)
	if s.Target != "" {
		l += " " + s.Target
	}
	if s.Action != "" {
		l += " action=" + s.Action
	}
	if s.Text != "" {
		l += ": " + strconv.Quote(clip(s.Text))
	}
	switch {
	case !s.Done:
		return l + " → not finished"
	case s.Failed:
		return l + " → failed"
	}
	return l + " → ok"
}

// ToolName drops the MCP server prefix: "fleet-fleet_send" and
// "mcp__fleet__fleet_send" are fleet_send.
func ToolName(t string) string {
	if i := strings.LastIndex(t, "fleet_"); i > 0 {
		return t[i:]
	}
	return t
}

// clip is s on one line, cut to 160 runes.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

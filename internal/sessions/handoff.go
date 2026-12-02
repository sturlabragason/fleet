package sessions

import (
	"fmt"
	"os"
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
	turns := recentTurns(steps, room)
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
	return strings.Join(parts, sep)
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

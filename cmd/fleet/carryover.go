package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sessions"
)

// carryOver is what a fresh admiral must hear about the session it replaces
// (ADR-196, ADR-231): the user's messages that were never answered, each
// with the agent the old admiral was last working with, and its last steps,
// each marked done or cut off ("" = nothing to carry).
func carryOver(d draft) string {
	var parts []string
	if m := lastMessages(d); m != "" {
		parts = append(parts, m)
	}
	if m := lastSteps(d); m != "" {
		parts = append(parts, m)
	}
	return strings.Join(parts, "\n\n")
}

// resumeNote is what an admiral resumed on its own session must hear: its
// transcript has the rest, but a resumed tool does not start a turn on its
// own ("" = nothing).
func resumeNote(d draft) string {
	var parts []string
	if n := len(d.Unanswered); n > 0 {
		parts = append(parts, fmt.Sprintf("## Last user messages\n\nThe restart came before you answered the last %d user message(s) in your transcript. Answer them first.", n))
	}
	d.Unanswered = nil
	if m := lastMessages(d); m != "" {
		parts = append(parts, m)
	}
	var cut []string
	for _, s := range d.Steps {
		if s.Tool != "" && !s.Done {
			cut = append(cut, stepLine(s))
		}
	}
	if len(cut) > 0 {
		parts = append(parts, "## Cut off by the restart\n\nThese calls never returned: check whether they took effect before you redo them.\n\n"+strings.Join(cut, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

func lastMessages(d draft) string {
	if len(d.Unanswered) == 0 && len(d.Copies) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Last user messages\n\nThe user sent these to the previous admiral and it was replaced before it answered them. Answer them first, oldest first, in the thread they belong to:")
	quote := func(m, note string) {
		b.WriteString("\n\n> " + strings.ReplaceAll(m, "\n", "\n> "))
		if note != "" {
			b.WriteString("\n(" + note + ")")
		}
	}
	for _, m := range d.Unanswered {
		quote(m, lastTarget(d.Steps, m))
	}
	for _, c := range d.Copies {
		note := "copied off the screen as the restart came, so its end may be missing"
		if c.Unsure {
			note += "; the user sent or cleared it while the admiral was working, so confirm before acting on it"
		}
		if t := lastTarget(d.Steps, ""); t != "" {
			note += "; " + t
		}
		quote(c.Text, note)
	}
	return b.String()
}

// lastTarget names the agent the old admiral last addressed before unanswered
// message m, or before the end for m == "".
func lastTarget(steps []sessions.Step, m string) string {
	target := ""
	for _, s := range steps {
		if m != "" && s.User == m && !s.Seen {
			break
		}
		if s.Target != "" {
			target = sessions.ToolName(s.Tool) + " " + s.Target
		}
	}
	if target == "" {
		return ""
	}
	return "sent while the previous admiral was last working on: " + target
}

func lastSteps(d draft) string {
	n := len(d.Steps)
	if n == 0 || (len(d.Unanswered) == 0 && unfinished(d.Steps) == 0 && isHandoff(d.Steps[n-1])) {
		return "" // its handoff note is the last word
	}
	var b strings.Builder
	b.WriteString("## What the previous admiral was doing\n\nIts last steps, oldest first. Steps after its fleet_handoff are not in the handoff note. NOT FINISHED means the restart cut the call off: check whether it took effect (fleet_info, the agent's pane) before you redo it. A user message the old admiral saw but did not pass on yet still needs passing on.")
	if d.Busy {
		b.WriteString(" It was still mid-turn when it was replaced.")
	}
	b.WriteString("\n")
	for _, s := range d.Steps {
		b.WriteString("\n" + stepLine(s))
	}
	return b.String()
}

func stepLine(s sessions.Step) string {
	if s.User != "" {
		state := "seen"
		if !s.Seen {
			state = "NOT ANSWERED"
		}
		return "- user: " + strconv.Quote(clip(s.User)) + " (" + state + ")"
	}
	line := "- " + sessions.ToolName(s.Tool)
	if s.Target != "" {
		line += " " + s.Target
	}
	if s.Text != "" && !isHandoff(s) {
		line += ": " + strconv.Quote(clip(s.Text))
	}
	switch {
	case !s.Done:
		line += " (NOT FINISHED)"
	case s.Failed:
		line += " (failed)"
	default:
		line += " (done)"
	}
	if isHandoff(s) {
		line += " <- handoff note written here"
	}
	return line
}

// recentSteps keeps the user messages, fleet calls that name an agent or
// carry text, the handoff, and any call that never returned; the last
// maxSteps of them.
func recentSteps(steps []sessions.Step) []sessions.Step {
	var out []sessions.Step
	for _, s := range steps {
		fleetCall := strings.Contains(s.Tool, "fleet_") && (s.Target != "" || s.Text != "" || isHandoff(s))
		if s.User != "" || fleetCall || (s.Tool != "" && !s.Done) {
			out = append(out, s)
		}
	}
	return out[max(len(out)-maxSteps, 0):]
}

func unfinished(steps []sessions.Step) int {
	n := 0
	for _, s := range steps {
		if s.Tool != "" && !s.Done {
			n++
		}
	}
	return n
}

// isHandoff spots the handoff call by its old name or as fleet_admiral
// action=handoff (ADR-242).
func isHandoff(s sessions.Step) bool {
	return strings.HasSuffix(s.Tool, "fleet_handoff") || strings.HasSuffix(s.Tool, "fleet_admiral") && s.Action == "handoff"
}

// clip is s on one line, cut to 100 runes.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}

// transcriptHandoff is the swap handoff built from the old admiral's
// transcript under the handoff budget (ADR-256): head, then its first user
// message as the original request, its recent turns and the transcript's
// path. "" when there is no transcript or no user message in it.
func transcriptHandoff(f *fleet.Fleet, id, head string) string {
	path := f.Transcript(id)
	if path == "" {
		return ""
	}
	steps := userSteps(path)
	i := slices.IndexFunc(steps, func(s sessions.Step) bool { return s.User != "" })
	if i < 0 {
		return ""
	}
	h := sessions.Handoff{
		Request:     steps[i].User,
		Instruction: "You are the fresh admiral. Carry on where the previous one left off: answer any user message it left unanswered first.",
		Steps:       steps,
		Log:         path,
		Tiers:       prefs.LoadHandoffTiers(),
	}
	return head + "\n\n" + h.Text(handoffCap()-len(head)-3)
}

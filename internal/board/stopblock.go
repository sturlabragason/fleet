package board

import (
	"strings"
	"time"
)

// StopReason is what fleet's Stop hook tells an agent that tries to stop
// while it owes a report (ADR-105).
const StopReason = "Call fleet_report (done, blocked or question) before stopping."

// DoneRefusedPrefix starts the progress report fleet files for a done its
// gates refuse.
const DoneRefusedPrefix = "done refused by fleet"

// OwesReport reports whether the agent holds a task and has not ended it:
// fleet handed it work (PromptAt) or a task card, it is not the user's
// (ADR-61), and no report since PromptAt ended its turn (Report.Ends).
// It is ADR-68's no-report test without the idle timer, for the moment the
// tool says the turn ends.
func (a *Agent) OwesReport(now time.Time) bool {
	if a == nil || (a.PromptAt.IsZero() && a.Card == nil) || a.WithUser(now) {
		return false
	}
	r := a.Report
	return r == nil || r.At.Before(a.PromptAt) || !r.Ends()
}

// Ends reports whether r ends the agent's turn: done, blocked or question,
// or a progress report with a "paused: <what> <URL>" line, a wait on CI, a
// review or a click that is not a blocker. A refused done is filed as
// progress with the agent's summary, paused: line and all, and ends nothing.
func (r *Report) Ends() bool {
	if r.State != "progress" {
		return true
	}
	if strings.HasPrefix(r.Summary, DoneRefusedPrefix) {
		return false
	}
	for line := range strings.Lines(r.Summary) {
		if strings.HasPrefix(strings.TrimSpace(line), "paused:") {
			return true
		}
	}
	return false
}

// BlockStop decides a Stop/agentStop hook: block when the agent owes a
// report, the tool says this stop is not already a blocked one's retry
// (hookActive, Claude's stop_hook_active), and fleet has not blocked a stop
// since the agent's last prompt (blockedAt, fleet's own marker, which also
// covers a tool that never sets hookActive). So at most one block per
// prompt, never two in a turn (ADR-105).
func (a *Agent) BlockStop(now time.Time, hookActive bool, blockedAt time.Time) bool {
	if hookActive || !a.OwesReport(now) {
		return false
	}
	return blockedAt.IsZero() || blockedAt.Before(a.PromptAt)
}

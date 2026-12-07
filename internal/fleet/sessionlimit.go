package fleet

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
)

// Session limits (ADR-314). Copilot stops a session for good once its own
// session limit is hit: every prompt after it gets the same notice back and
// autopilot gives up, so the agent can neither work nor report. Fleet reads
// the notice from the ACP transcript, shows the agent "limited", files a
// blocked report for it once, and refuses prompts to it, until the agent
// works without the notice again.

// sessionLimitNotice ends the agent message Copilot prints when it stops.
const sessionLimitNotice = "Session limit reached. Increase or unset the session limit to continue."

// autopilotStopped is the warning Copilot's autopilot adds after the notice.
const autopilotStopped = "Warning: Autopilot stopped"

// SessionLimitLine is the line a session-limited agent shows.
const SessionLimitLine = "session limit reached; hand over to a fresh agent with its brief"

// SessionLimitReport is the blocked report fleet files for the agent.
const SessionLimitReport = SessionLimitLine + ". Its tool takes no more turns in this session, so it cannot report or write result.md itself, and fleet refuses sends to it. " +
	"Read its branch and worktree, fleet_close it, and spawn a fresh agent with its brief and what it left."

// ErrSessionLimit refuses a prompt to a session-limited agent.
var ErrSessionLimit = errors.New(SessionLimitLine)

// sessionLimitEntry is whether the transcript ends on the notice after
// entry e, given it did before (was): the notice sets it, the autopilot
// warning that follows keeps it, any other agent text or tool call clears it.
func sessionLimitEntry(e acphost.Entry, was bool) bool {
	if e.Kind == acphost.KindTool {
		return false
	}
	text := strings.TrimSpace(e.Text)
	switch {
	case strings.HasSuffix(text, sessionLimitNotice):
		return true
	case strings.HasPrefix(text, autopilotStopped), text == "":
		return was
	}
	return false
}

// noteSessionLimit records on a whether its transcript ends on the notice.
func noteSessionLimit(a *board.Agent, hit bool, now time.Time) {
	switch {
	case !hit:
		a.SessionLimit, a.SessionLimitTold = time.Time{}, time.Time{}
	case a.SessionLimit.IsZero():
		a.SessionLimit = now
	}
}

// sessionLimitStatus is next for a session-limited agent: "limited" unless
// it works (the user raised the limit in its pane).
func sessionLimitStatus(a *board.Agent, next string) string {
	if a.SessionLimit.IsZero() || next == string(status.Working) {
		return next
	}
	a.Stuck = nil
	a.LastLine = SessionLimitLine
	return string(status.Limited)
}

// sessionLimitTell reports whether a's session limit is still to be told,
// and marks it told: its report is set here, under the board lock, so the
// same poll neither nudges it nor wakes its owner for "no report".
func sessionLimitTell(a *board.Agent, now time.Time) bool {
	if a.SessionLimit.IsZero() || !a.SessionLimitTold.IsZero() {
		return false
	}
	a.SessionLimitTold, a.NoReportTold = now, now
	a.Report = &board.Report{State: "blocked", Summary: SessionLimitReport, At: now}
	return true
}

// refuseSessionLimited is ErrSessionLimit for a prompt to a session-limited
// agent, nil for any other op or agent.
func (f *Fleet) refuseSessionLimited(name string, op string) error {
	switch op {
	case acphost.OpPrompt, acphost.OpSteer, acphost.OpSendNow:
	default:
		return nil
	}
	if a := f.Store.Load().Agents[name]; a != nil && !a.SessionLimit.IsZero() {
		return fmt.Errorf("%s: %w", name, ErrSessionLimit)
	}
	return nil
}

package board

import (
	"strconv"
	"strings"
	"time"
)

// DriverACP is Agent.Driver for an agent run over ACP.
const DriverACP = "acp"

// ACP reports whether the agent runs under the acp driver.
func (a *Agent) ACP() bool { return a != nil && a.Driver == DriverACP }

// DriverName is "acp" or "tmux"; an agent with no driver recorded (every
// one before v1.0.0) runs on tmux.
func (a *Agent) DriverName() string {
	if a.ACP() {
		return DriverACP
	}
	return "tmux"
}

// WhereName is Where, or "local" for an agent on this machine.
func (a *Agent) WhereName() string {
	if a.Where == "" {
		return "local"
	}
	return a.Where
}

// WhereBadge is the short badge of a remote agent, "☁ homelab" for
// "cluster:admin@homelab": the target after its last "@" or "/", else the
// kind. "" for a local agent.
func WhereBadge(where string) string {
	if where == "" {
		return ""
	}
	kind, target, _ := strings.Cut(where, ":")
	if i := strings.LastIndexAny(target, "@/"); i >= 0 && i < len(target)-1 {
		target = target[i+1:]
	}
	if target == "" {
		target = kind
	}
	return "☁ " + target
}

// UserHold is how long after the user's last key press in an agent's pane
// the agent still counts as theirs: no auto-close in that time (ADR-61).
var UserHold = 10 * time.Minute

// WithUser reports whether the agent is the user's right now: flagged
// interactive, or typed in within UserHold (ADR-61).
func (a *Agent) WithUser(now time.Time) bool {
	return a.Interactive || (!a.UserAt.IsZero() && now.Sub(a.UserAt) < UserHold)
}

// NoReportAfter is how long an agent must sit idle before a missing report
// counts: a turn boundary inside one task (autopilot, a background shell
// finishing) is idle for a moment and then works again.
var NoReportAfter = 20 * time.Second

// NoReport reports whether the agent ended its turn mid-task: idle for
// NoReportAfter, given work by fleet, and with no report since then that
// ends its turn (Report.Ends): a progress report ends it only with a paused:
// line. An agent the user
// is talking to is never flagged: idle there is waiting for the user (ADR-68).
// A screen that changed within NoReportAfter is not idle, whatever the
// patterns read (fleet#12). Once the owner was told in this idle spell the
// flag stays, so a ticking footer (agy's quota countdown) can't blink it.
func (a *Agent) NoReport(now time.Time) bool {
	if a.Status != "idle" || a.PromptAt.IsZero() || a.WithUser(now) {
		return false
	}
	told := !a.NoReportTold.Before(a.PromptAt) && !a.NoReportTold.Before(a.StatusSince)
	if !told && !a.stillFor(now, NoReportAfter) {
		return false
	}
	r := a.Report
	return r == nil || r.At.Before(a.PromptAt) || !r.Ends()
}

// stillFor reports whether the agent has been idle and its pane screen
// unchanged for at least d.
func (a *Agent) stillFor(now time.Time, d time.Duration) bool {
	return now.Sub(a.StatusSince) >= d && now.Sub(a.LastChange) >= d
}

// UserTyping is how recent the user's last key press in an agent's pane
// must be to count as typing there right now (ADR-61, ADR-68).
var UserTyping = 30 * time.Second

// UserNoReport is NoReport for an agent the user is talking to: its latest
// turn ended NoReportAfter ago with no report of any kind since the turn
// began, and the user has not pressed a key in its pane for UserTyping.
// Such an agent reports progress, not done, so any report ends a turn. The
// board marks it softly and nobody is woken (ADR-68 amendment).
func (a *Agent) UserNoReport(now time.Time) bool {
	if a.Status != "idle" || a.TurnAt.IsZero() || !a.WithUser(now) || !a.stillFor(now, NoReportAfter) {
		return false
	}
	if !a.UserAt.IsZero() && now.Sub(a.UserAt) < UserTyping {
		return false
	}
	return a.Report == nil || a.Report.At.Before(a.TurnAt)
}

// Answered reports whether the agent's newest report is a question or
// blocked report and a turn started after it, or the admiral closed it
// (AskHandled): someone answered it (ADR-90, fleet#14).
func (a *Agent) Answered() bool {
	r := a.Report
	return r != nil && (r.State == "question" || r.State == "blocked") && (a.TurnAt.After(r.At) || a.AskHandled.After(r.At))
}

// ReportLabel is the latest report's state as tiles and fleet_status show
// it: "answered (was blocked)" once its ask is answered, so a block the
// agent has moved past never reads as a live one; else the state itself.
func (a *Agent) ReportLabel() string {
	if a.Report == nil {
		return ""
	}
	if a.Answered() {
		return "answered (was " + a.Report.State + ")"
	}
	return a.Report.State
}

// OpenAsk reports whether the agent's newest report is a question or
// blocked report nobody has answered yet: no turn started and nothing was
// sent to it since, and the admiral has not closed it (ADR-90). It waits on
// the user whatever the screen shows (ADR-130).
func (a *Agent) OpenAsk() bool {
	r := a.Report
	return r != nil && (r.State == "question" || r.State == "blocked") && !a.TurnAt.After(r.At) && !a.PromptAt.After(r.At) && !a.AskHandled.After(r.At)
}

// Age is a duration in its largest whole unit: 30s, 5m, 8h, 2d.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(max(int(d/time.Second), 0)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// Asking reports whether the agent sits idle on an open question: its newest
// report is a question, no turn has started since and fleet has sent it
// nothing since (a send queued mid-turn is the answer too) (ADR-90, fleet#10).
func (a *Agent) Asking() bool {
	return a.Status == "idle" && a.OpenAsk() && a.Report.State == "question"
}

// Shown is the status to draw: "waiting" for an agent Asking, else Status.
// The stored status stays idle, as for no report (ADR-68 rejected (c)).
func (a *Agent) Shown() string {
	if a.Asking() {
		return "waiting"
	}
	return a.Status
}

// NoReportTag is the agent's @fleet_noreport pane value: "1" for NoReport,
// "user" for UserNoReport, "" for neither.
func (a *Agent) NoReportTag(now time.Time) string {
	switch {
	case a.NoReport(now):
		return "1"
	case a.UserNoReport(now):
		return "user"
	}
	return ""
}

// Main is the name of the admiral every fleet has (DESIGN §6.12).
const Main = "main"

// Owner is the name of the admiral that owns the agent: main when none is set.
func (a *Agent) Owner() string {
	if a.Admiral == "" {
		return Main
	}
	return a.Admiral
}

// SetOwner gives the agent to an admiral; main is stored as "" so the board
// stays what older builds wrote.
func (a *Agent) SetOwner(name string) {
	if name == Main {
		name = ""
	}
	a.Admiral = name
}

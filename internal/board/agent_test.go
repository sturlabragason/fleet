package board

import (
	"testing"
	"time"
)

func TestNoReport(t *testing.T) {
	now := time.Now()
	task := now.Add(-time.Hour)
	idle := func(mod func(*Agent)) *Agent {
		a := &Agent{Status: "idle", StatusSince: now.Add(-time.Minute), PromptAt: task}
		if mod != nil {
			mod(a)
		}
		return a
	}
	for _, c := range []struct {
		name string
		a    *Agent
		want bool
	}{
		{"idle after a task, no report", idle(nil), true},
		{"progress is not an ending", idle(func(a *Agent) { a.Report = &Report{State: "progress", At: now} }), true},
		{"done before this task", idle(func(a *Agent) { a.Report = &Report{State: "done", At: task.Add(-time.Second)} }), true},
		{"done", idle(func(a *Agent) { a.Report = &Report{State: "done", At: now} }), false},
		{"question", idle(func(a *Agent) { a.Report = &Report{State: "question", At: now} }), false},
		{"never given a task (adopted)", idle(func(a *Agent) { a.PromptAt = time.Time{} }), false},
		{"working", idle(func(a *Agent) { a.Status = "working" }), false},
		{"parked", idle(func(a *Agent) { a.Status = "parked" }), false},
		{"between turns", idle(func(a *Agent) { a.StatusSince = now.Add(-time.Second) }), false},
		{"screen still changing", idle(func(a *Agent) { a.LastChange = now.Add(-5 * time.Second) }), false},
		{"screen still for the window", idle(func(a *Agent) { a.LastChange = now.Add(-NoReportAfter) }), true},
		{"told this idle spell, then the footer ticked", idle(func(a *Agent) {
			a.NoReportTold, a.LastChange = now.Add(-30*time.Second), now.Add(-time.Second)
		}), true},
		{"told before this idle spell, screen changing", idle(func(a *Agent) {
			a.NoReportTold, a.LastChange = now.Add(-2*time.Minute), now.Add(-time.Second)
		}), false},
		{"told for an earlier task, screen changing", idle(func(a *Agent) {
			a.NoReportTold, a.LastChange = task.Add(-time.Second), now.Add(-time.Second)
		}), false},
		{"told but working again", idle(func(a *Agent) { a.Status, a.NoReportTold = "working", now.Add(-30*time.Second) }), false},
		{"interactive", idle(func(a *Agent) { a.Interactive = true }), false},
		{"user typed lately", idle(func(a *Agent) { a.UserAt = now.Add(-time.Minute) }), false},
	} {
		if got := c.a.NoReport(now); got != c.want {
			t.Errorf("%s: NoReport = %v, want %v", c.name, got, c.want)
		}
	}
}

// The user's agents get the soft flag: a turn that ended with no report of
// any kind since it began, while the user is not typing (ADR-68 amendment).
func TestUserNoReport(t *testing.T) {
	now := time.Now()
	turn := now.Add(-10 * time.Minute)
	idle := func(mod func(*Agent)) *Agent {
		// An agent the user typed in on 2026-11-09: a progress report from
		// an earlier turn, then "Logging everything now." and idle.
		a := &Agent{Status: "idle", StatusSince: now.Add(-time.Minute), TurnAt: turn,
			UserAt: now.Add(-2 * time.Minute), Report: &Report{State: "progress", At: turn.Add(-time.Hour)}}
		if mod != nil {
			mod(a)
		}
		return a
	}
	for _, c := range []struct {
		name      string
		a         *Agent
		user, tag string
	}{
		{"typed lately, turn ended without a report", idle(nil), "user", "user"},
		{"interactive, turn ended without a report", idle(func(a *Agent) { a.Interactive, a.UserAt = true, time.Time{} }), "user", "user"},
		{"progress in this turn ends it", idle(func(a *Agent) { a.Report = &Report{State: "progress", At: turn.Add(time.Minute)} }), "", ""},
		{"no report ever", idle(func(a *Agent) { a.Report = nil }), "user", "user"},
		{"the user is typing", idle(func(a *Agent) { a.UserAt = now.Add(-5 * time.Second) }), "", ""},
		{"between turns", idle(func(a *Agent) { a.StatusSince = now.Add(-time.Second) }), "", ""},
		{"screen still changing", idle(func(a *Agent) { a.LastChange = now.Add(-5 * time.Second) }), "", ""},
		{"working", idle(func(a *Agent) { a.Status = "working" }), "", ""},
		{"no turn seen", idle(func(a *Agent) { a.TurnAt = time.Time{} }), "", ""},
		{"not the user's any more: the hard flag", idle(func(a *Agent) { a.UserAt, a.PromptAt = now.Add(-time.Hour), turn }), "", "1"},
		{"not the user's, never handed work", idle(func(a *Agent) { a.UserAt = now.Add(-time.Hour) }), "", ""},
	} {
		got := ""
		if c.a.UserNoReport(now) {
			got = "user"
		}
		if got != c.user {
			t.Errorf("%s: UserNoReport = %q, want %q", c.name, got, c.user)
		}
		if tag := c.a.NoReportTag(now); tag != c.tag {
			t.Errorf("%s: NoReportTag = %q, want %q", c.name, tag, c.tag)
		}
	}
}

// A question or blocked report waits for an answer until the agent's next
// turn starts, and counts as answered from then on (ADR-90, fleet#10, #14).
func TestAskingAndAnswered(t *testing.T) {
	now := time.Now()
	asked := now.Add(-time.Hour)
	agent := func(state string, turnAt time.Time, st string) *Agent {
		return &Agent{Status: st, TurnAt: turnAt, Report: &Report{State: state, At: asked}}
	}
	for _, c := range []struct {
		name            string
		a               *Agent
		asking, answers bool
		shown           string
	}{
		{"question, idle since", agent("question", asked.Add(-time.Minute), "idle"), true, false, "waiting"},
		{"question, no turn ever seen", agent("question", time.Time{}, "idle"), true, false, "waiting"},
		{"question, answered by a send queued mid-turn", func() *Agent {
			a := agent("question", asked.Add(-time.Minute), "idle")
			a.PromptAt = asked.Add(time.Second)
			return a
		}(), false, false, "idle"},
		{"question, closed by the admiral", func() *Agent {
			a := agent("question", asked.Add(-time.Minute), "idle")
			a.AskHandled = asked.Add(time.Second)
			return a
		}(), false, true, "idle"},
		{"question, closed before a newer question", func() *Agent {
			a := agent("question", asked.Add(-time.Minute), "idle")
			a.AskHandled = asked.Add(-time.Second)
			return a
		}(), true, false, "waiting"},
		{"question, still in its turn", agent("question", asked.Add(-time.Minute), "working"), false, false, "working"},
		{"question, a menu on screen", agent("question", asked.Add(-time.Minute), "waiting"), false, false, "waiting"},
		{"question, next turn started", agent("question", asked.Add(time.Minute), "working"), false, true, "working"},
		{"question, next turn ended", agent("question", asked.Add(time.Minute), "idle"), false, true, "idle"},
		{"blocked, next turn started", agent("blocked", asked.Add(time.Minute), "working"), false, true, "working"},
		{"blocked, idle since", agent("blocked", asked.Add(-time.Minute), "idle"), false, false, "idle"},
		{"progress is never answered", agent("progress", asked.Add(time.Minute), "idle"), false, false, "idle"},
		{"no report", &Agent{Status: "idle", TurnAt: asked}, false, false, "idle"},
	} {
		if got := c.a.Asking(); got != c.asking {
			t.Errorf("%s: Asking = %v, want %v", c.name, got, c.asking)
		}
		if got := c.a.Answered(); got != c.answers {
			t.Errorf("%s: Answered = %v, want %v", c.name, got, c.answers)
		}
		if got := c.a.Shown(); got != c.shown {
			t.Errorf("%s: Shown = %q, want %q", c.name, got, c.shown)
		}
	}
}

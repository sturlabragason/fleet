package fleet

import (
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// MaxOpenNudges is how many times per task fleet sends an agent that went
// idle without a report the open items of its todo list before it leaves
// the agent to the owner's no-report wake (ADR-300).
const MaxOpenNudges = 3

// openNudgeItems caps the items one nudge lists.
const openNudgeItems = 5

type openNudge struct{ name, text string }

// openNudgeText counts one nudge for agent a and returns its text, or ""
// when a's todo list has no open item or the task used up MaxOpenNudges.
// The count restarts with each new task (TaskAt).
func openNudgeText(a *board.Agent, open todolist.List) string {
	if !a.OpenNudgeTask.Equal(a.TaskAt) {
		a.OpenNudges, a.OpenNudgeTask = 0, a.TaskAt
	}
	if len(open) == 0 || a.OpenNudges >= MaxOpenNudges {
		return ""
	}
	a.OpenNudges++
	items := make([]string, 0, openNudgeItems+1)
	for _, l := range open.Lines(openNudgeItems) {
		items = append(items, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- [ ]")))
	}
	return "[fleet] Open items: " + strings.Join(items, "; ") + ". Continue, or report blocked."
}

// nudgeOpen is openNudgeText for agent a with its own todo list: "" when
// it has none or it can't be read.
func (f *Fleet) nudgeOpen(a *board.Agent) string {
	l, ok, err := todolist.Read(f.TodoPath(a.Name))
	if err != nil {
		logx.For("fleet").Warn("todo list unreadable", "agent", a.Name, "err", err)
	}
	if !ok {
		return ""
	}
	return openNudgeText(a, l.Open())
}

// sendOpenNudge types a nudge into the agent. Send records it as a prompt,
// which re-arms the no-report check for the turn it starts.
func (f *Fleet) sendOpenNudge(n openNudge) {
	if err := f.Send(n.name, n.text); err != nil {
		logx.For("fleet").Warn("open-items nudge not sent", "agent", n.name, "err", err)
	}
}

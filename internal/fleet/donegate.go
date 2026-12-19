package fleet

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/tools"
)

// MaxDoneBounces is how many done reports fleet sends back to an agent
// before it hands the agent to the admiral as blocked (ADR-160).
const MaxDoneBounces = 2

// DoneRefused starts fleet's reply to a refused done; Report returns the
// reply as its note, so a caller shows it alone (Refused).
const DoneRefused = "[fleet] Your done report was not accepted: "

// Refused is whether Report's note is a refused done rather than a note on
// a filed report.
func Refused(note string) bool { return strings.HasPrefix(note, DoneRefused) }

// gateVerdict is what the done gate makes of a done report. state "" lets
// it through; otherwise the report is filed with state and summary instead,
// and reply, when set, goes back to the agent.
type gateVerdict struct {
	state, summary, reply string
	handoff               *board.Handoff // set: a done let through as a CI handoff (ADR-267)
}

// doneGate checks a done report against the agent's todo list (ADR-283),
// its own work (ADR-160) and its queue (ADR-164): a done that leaves an open
// todo item, uncommitted changes, an unmerged branch or tweaks the agent has
// not had yet (left) goes back to the agent, at most MaxDoneBounces times,
// then to the admiral as blocked.
// An agent that may not merge and has only an unmerged branch left is done,
// filed as awaiting merge for its reader (ADR-351). The work check lets through what fleet
// can't attribute: no spawn baseline, a checkout shared with another agent,
// git state it can't read, a remote agent and an agent the user is talking
// to. A code change with no code-map read goes back once (ADR-282, mapGate).
// The todo and queue checks let through a remote agent (fleet's reply may not
// reach it) and a done with a "queue:" line, the agent's stated exception
// (jumpRule).
func (f *Fleet) doneGate(me, summary string, left []todo.Item) gateVerdict {
	b := f.Store.Load()
	a := b.Agents[me]
	if a == nil {
		return gateVerdict{}
	}
	if IsReadOnly(a.Card) {
		return gateVerdict{} // it could not have left work behind
	}
	if open := f.todoOpen(a); len(open) > 0 && a.Where == "" && !queueException(summary) {
		return f.bounce(me, summary, fmt.Sprintf("%d open item(s) on its todo list", len(open)), "open_todo",
			todoText(f.TodoPath(me), open), nil)
	}
	merge := mayMerge(a)
	reason, reply, code := f.workLeft(b, a, summary), "", "unmerged"
	uncommitted := strings.Contains(reason, "uncommitted changes")
	if reviewOnly(a) && !uncommitted {
		reason = "" // its committed branch waits for the user's review, not a merge
	}
	if !uncommitted && !superseded(summary) && !sharedDir(b, a) && f.userBlocker(a) == "" {
		if v, ok := f.mapBounce(a, summary); ok {
			return v
		}
	}
	if h := handoffFor(a, reason, merge, time.Now()); h != nil {
		if a.DoneBounces > 0 || a.MapNudged {
			f.resetBounces(me)
		}
		return gateVerdict{handoff: h}
	}
	switch {
	case reason != "" && !merge && !uncommitted:
		if a.DoneBounces > 0 || a.MapNudged {
			f.resetBounces(me)
		}
		return gateVerdict{state: "done", summary: awaitingMerge(a, reason, summary)}
	case reason != "":
		reply = bounceText(reason, merge)
		if uncommitted {
			code = "uncommitted"
		}
	case len(left) > 0 && a.Where == "" && !queueException(summary):
		reason, code = fmt.Sprintf("%d queued tweak(s) not handled yet", len(left)), "open_queue"
		reply = queueText(left)
	}
	if reason == "" {
		if a.DoneBounces > 0 || a.MapNudged {
			f.resetBounces(me)
		}
		return gateVerdict{}
	}
	var shown []string
	if code == "open_queue" {
		shown = uuids(left) // the reply lists them
	}
	return f.bounce(me, summary, reason, code, reply, shown)
}

// AwaitingMerge starts the done fleet files for an agent that may not merge
// and left only its committed branch (ADR-351): the work is finished and
// the report's reader merges it.
const AwaitingMerge = "awaiting merge"

// awaitingMerge is the summary of such a done: what is left, who merges
// it and how, then the agent's own summary.
func awaitingMerge(a *board.Agent, reason, summary string) string {
	how := "merge its branch"
	if a.Worktree != nil && a.Worktree.Branch != "" {
		how = "`fleet merge --queue " + a.Worktree.Branch + "`"
	}
	return fmt.Sprintf("%s: %s; this agent may not merge (effort %s, no merge-local), so you merge it: %s. %s",
		AwaitingMerge, reason, effortOf(a), how, summary)
}

// bounce refuses agent me's done for reason: it sends reply back, at most
// MaxDoneBounces times, then files the done as blocked for the admiral.
// shown, when set, are the queued tweaks the reply lists (ADR-164).
func (f *Fleet) bounce(me, summary, reason, code, reply string, shown []string) gateVerdict {
	var a *board.Agent
	n, over := 0, false
	if err := f.Store.Update(func(b *board.Board) error {
		if a = b.Agents[me]; a != nil {
			if over = a.DoneBounces >= MaxDoneBounces; !over {
				a.DoneBounces++
				if shown != nil {
					a.TweaksShown = shown
				}
			}
			n = a.DoneBounces
		}
		return nil
	}); err != nil || a == nil {
		logx.For("fleet").Warn("done gate not recorded", "agent", me, "err", err)
		return gateVerdict{}
	}
	if over {
		code = "max_bounces"
	}
	f.Store.AppendEvent(board.Intervention(time.Now(), a, board.KindDoneRefused, code))
	if over {
		return gateVerdict{state: "blocked", summary: fmt.Sprintf(
			"done refused %d times, work still left: %s. %s", n, reason, summary)}
	}
	logx.For("fleet").Info("done refused", "agent", me, "reason", reason, "bounce", n)
	return gateVerdict{
		state:   "progress",
		summary: fmt.Sprintf("%s (%d/%d): %s. %s", board.DoneRefusedPrefix, n, MaxDoneBounces, reason, summary),
		reply:   reply,
	}
}

// workLeft is the agent's own work a done leaves behind ("" = none, or
// fleet can't attribute it).
func (f *Fleet) workLeft(b *board.Board, a *board.Agent, summary string) string {
	if a.Where != "" || a.Baseline == nil || superseded(summary) || sharedDir(b, a) || f.userBlocker(a) != "" {
		return ""
	}
	r := AgentBlocker(a)
	if r == "git state unreadable" || r == "no main or master branch" {
		return ""
	}
	return r
}

// queueException is a done whose summary has a "queue:" line: the agent
// reports done with tweaks open under one of the queue rule's exceptions.
func queueException(summary string) bool {
	for l := range strings.SplitSeq(summary, "\n") {
		if strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(l), "- "), "queue:") {
			return true
		}
	}
	return false
}

// uuids are the items' UUIDs.
func uuids(is []todo.Item) []string {
	out := make([]string, len(is))
	for n, i := range is {
		out[n] = i.UUID
	}
	return out
}

// queueText is fleet's reply to a done refused for open tweaks.
func queueText(left []todo.Item) string {
	var b strings.Builder
	b.WriteString(DoneRefused + "your queue still has tweaks that had not reached you; here they are, and they count as" +
		" delivered now:")
	for _, i := range left {
		b.WriteString("\n- " + i.Line())
	}
	b.WriteString("\nWork them in order, then report done again. " + jumpRule)
	return b.String()
}

// resetBounces clears the refusal count and the code-map nudge once a done
// passes clean, so the agent's next task starts with its full
// MaxDoneBounces and its own nudge. The run keeps its
// lifetime refusals as done_refused events (ADR-187).
func (f *Fleet) resetBounces(me string) {
	if err := f.Store.Update(func(b *board.Board) error {
		if a := b.Agents[me]; a != nil {
			a.DoneBounces, a.MapNudged = 0, false
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("done bounces not reset", "agent", me, "err", err)
	}
}

// bounceText is fleet's reply to a refused done: what is left and the steps
// that finish it.
func bounceText(reason string, merge bool) string {
	steps := "commit your work on your branch"
	if merge {
		steps = "commit your work, `fleet merge` it into local main"
	}
	return DoneRefused + reason + ". Finish it: " + steps +
		" (or report done with \"superseded by <X>\" if the work is not needed), then report done again." +
		" If you can't, report blocked to the admiral; don't ask the user."
}

// superseded is a done whose summary says its work was replaced, which
// passes the gate with the work left in place for the admiral to see.
func superseded(summary string) bool {
	return strings.Contains(strings.ToLower(summary), "superseded")
}

// sharedDir is an agent without a worktree of its own whose dir another
// agent on the board also works in: fleet can't tell whose files are whose.
func sharedDir(b *board.Board, a *board.Agent) bool {
	if a.Worktree != nil {
		return false
	}
	dir := filepath.Clean(a.Dir)
	for _, o := range b.Agents {
		if o.Name != a.Name && filepath.Clean(o.Dir) == dir {
			return true
		}
	}
	return false
}

// mayMerge is whether the agent may merge into local main itself: a pro
// playbook does, and any card that grants merge-local, push-main or release.
func mayMerge(a *board.Agent) bool {
	if reviewOnly(a) {
		return false
	}
	if effortOf(a) == playbook.Pro {
		return true
	}
	if a.Card == nil {
		return false
	}
	return slices.ContainsFunc(a.Card.May, grantsMerge)
}

// ReviewOnly is the `may` entry for an agent whose branch the user reviews
// before anything merges (fleet burn, ADR-190): it never merges itself, and
// a done that leaves only its committed branch passes the gate.
const ReviewOnly = "review-only"

func reviewOnly(a *board.Agent) bool {
	return a.Card != nil && slices.Contains(a.Card.May, ReviewOnly)
}

// ReadOnly is the `may` entry for an agent the tool itself keeps from
// running shell commands and writing files (ADR-209): it starts with the
// profile's readonly_args on every launch, wake and adopt, or not at all.
const ReadOnly = "read-only"

// IsReadOnly is whether card c makes its agent read-only.
func IsReadOnly(c *board.Card) bool { return c != nil && slices.Contains(c.May, ReadOnly) }

// ReadOnlyAgent reports whether the agent name runs on a read-only card.
func (f *Fleet) ReadOnlyAgent(name string) bool {
	a, ok := f.Store.Load().Agents[name]
	return ok && IsReadOnly(a.Card)
}

// readOnlyLaunch is the Launch.ReadOnly for card c on profile p, or an
// error when p can't enforce it on that driver: a read-only agent never
// starts without its restrictions.
func readOnlyLaunch(name string, p tools.Profile, c *board.Card, acp bool) (bool, error) {
	if !IsReadOnly(c) {
		return false, nil
	}
	if !p.CanReadOnly(acp) {
		return false, fmt.Errorf("%s is read-only, but its profile has no readonly_args that reach the tool on this driver", name)
	}
	return true, nil
}

// grantsMerge is whether one `may` entry lets the agent merge into local
// main: merge-local, push-main or release (ADR-129).
func grantsMerge(m string) bool {
	m = strings.ToLower(m)
	return m == "merge-local" || m == "push-main" || m == "release"
}

// effortOf is the agent's playbook level, with the spawn default for an
// agent that has none recorded.
func effortOf(a *board.Agent) playbook.Level {
	if a.Effort != "" {
		return playbook.Level(a.Effort)
	}
	return playbook.DefaultLevel(a.Worktree != nil)
}

// tell queues fleet's reply to an agent after its fleet_report has
// returned: on a goroutine in the MCP servers, else (the one-shot CLI, run
// inside the agent's own pane) through a detached `fleet send --queue`, so
// the pane is not typed into while the agent's command still runs.
func (f *Fleet) tell(name, text string) {
	if f.Tell == nil && f.Go == nil {
		cmd := tools.Silent("sleep 2; " + tools.Quote(f.Exe) + " send --queue " + tools.Quote(name) + " " + tools.Quote(text))
		if _, err := f.T.Run("run-shell", "-b", cmd); err != nil {
			logx.For("fleet").Warn("reply not delivered", "agent", name, "err", err)
		}
		return
	}
	send := f.Tell
	if send == nil {
		send = func(n, t string) error { _, err := f.Queue(n, t); return err }
	}
	job := func() {
		if err := send(name, text); err != nil {
			logx.For("fleet").Warn("reply not delivered", "agent", name, "err", err)
		}
	}
	if f.Go != nil {
		f.Go(job)
		return
	}
	job()
}

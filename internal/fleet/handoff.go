package fleet

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// HandoffPoll is how often fleet polls CI for one handed-off branch.
const HandoffPoll = time.Minute

// HandoffNoRun is how long a handoff waits for CI to start on its head
// before it goes back to the agent: the repo's CI may not run on fleet/.
const HandoffNoRun = 10 * time.Minute

// HandoffMaxAge is how long a handoff may wait for green CI and a merge
// before fleet gives it to the admiral.
const HandoffMaxAge = 45 * time.Minute

// HandoffMergeLease is how long a poll that started a merge holds the
// handoff, so no second poll checks the same branch while it runs.
const HandoffMergeLease = 30 * time.Minute

// handoffFor is the CI handoff a done report gets instead of a refusal
// (ADR-267): the agent may merge, and the only work left is its committed
// fleet/ branch, checked out and pushed as it is to a GitHub origin. nil
// otherwise.
func handoffFor(a *board.Agent, reason string, merge bool, now time.Time) *board.Handoff {
	if !merge || a.Worktree == nil || !strings.HasPrefix(a.Worktree.Branch, worktree.BranchPrefix) {
		return nil
	}
	if !strings.HasPrefix(reason, "not merged into ") && !strings.HasPrefix(reason, "worktree left behind (not merged into ") {
		return nil
	}
	dir := a.Worktree.Path
	head, ok := worktree.Pushed(dir, a.Worktree.Branch)
	if !ok {
		return nil
	}
	if cur, _ := gitOut(dir, "symbolic-ref", "--quiet", "HEAD"); strings.TrimSpace(cur) != "refs/heads/"+a.Worktree.Branch {
		return nil // its commits may be on another branch or a detached HEAD
	}
	if url, _ := gitOut(dir, "config", "--get", "remote."+worktree.Remote+".url"); !strings.Contains(url, "github.com") {
		return nil // fleet reads CI through gh; elsewhere the agent merges itself
	}
	return &board.Handoff{Branch: a.Worktree.Branch, Head: head, Dir: dir, Since: now, Publish: publishGrant(a)}
}

// PublishRelease and PublishPush are the card grants that let fleet push
// main, and release, once a repo's last CI handoff has landed (ADR-276).
const (
	PublishRelease = "release"
	PublishPush    = "push-main"
)

// publishGrant is the widest publish grant on a's card, "" for none.
func publishGrant(a *board.Agent) string {
	if a.Card == nil {
		return ""
	}
	for _, g := range []string{PublishRelease, PublishPush} {
		if slices.ContainsFunc(a.Card.May, func(m string) bool { return strings.EqualFold(m, g) }) {
			return g
		}
	}
	return ""
}

// HandoffNote is appended to a done report fleet took as a CI handoff.
func HandoffNote(h *board.Handoff) string {
	return fmt.Sprintf("[fleet] handed to CI merge: fleet merges %s into local main when CI on %.7s is green, "+
		"and sends a red run back to the agent (ADR-267).", h.Branch, h.Head)
}

// Handoff is name's pending CI handoff, nil when none.
func (f *Fleet) Handoff(name string) *board.Handoff {
	return f.Store.Load().Handoffs[name]
}

// setHandoff records or (h nil) drops name's handoff.
func setHandoff(b *board.Board, name string, h *board.Handoff) {
	if h == nil {
		delete(b.Handoffs, name)
		return
	}
	if b.Handoffs == nil {
		b.Handoffs = map[string]*board.Handoff{}
	}
	b.Handoffs[name] = h
}

// sweepHandoffs starts one CI poll per handoff due for one. The claim is on
// the board, so the overview and the watcher never poll the same branch
// twice in one HandoffPoll.
func (f *Fleet) sweepHandoffs(now time.Time) {
	for name, h := range f.Store.Load().Handoffs {
		if now.Sub(h.Polled) < HandoffPoll {
			continue
		}
		claimed := false
		if err := f.Store.Update(func(b *board.Board) error {
			if c := b.Handoffs[name]; c != nil && now.Sub(c.Polled) >= HandoffPoll {
				c.Polled, claimed = now, true
			}
			return nil
		}); err != nil || !claimed {
			continue
		}
		if err := f.runHandoff(name); err != nil {
			logx.For("fleet").Warn("CI handoff poll not started", "agent", name, "err", err)
		}
	}
}

// HandoffLease holds name's handoff for d from now: no poll starts before
// then. A merge takes HandoffMergeLease; 0 frees it for the next poll.
func (f *Fleet) HandoffLease(name string, d time.Duration) {
	if err := f.Store.Update(func(b *board.Board) error {
		if h := b.Handoffs[name]; h != nil {
			h.Polled = time.Now().Add(d)
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("CI handoff lease not set", "agent", name, "err", err)
	}
}

// runHandoff runs `fleet merge --handoff <name>` in the background, outside
// the refresh, so a merge check never holds the overview or the watcher.
func (f *Fleet) runHandoff(name string) error {
	if f.RunHandoff != nil {
		return f.RunHandoff(name)
	}
	_, err := f.T.Run("run-shell", "-b", tools.Silent(tools.Quote(f.Exe)+" merge --handoff "+tools.Quote(name)))
	return err
}

// HandoffMerged ends name's handoff after its branch reached main: a done
// report to its reader, which says whether other handoffs in the repo still
// wait. It returns the card's publish grant when none do: the batch is in,
// and the caller pushes (and releases) it (ADR-276). "" otherwise.
func (f *Fleet) HandoffMerged(name, text string) string {
	mains := map[string]string{} // handoff dir -> main checkout, read before the board lock
	for _, o := range f.Store.Load().Handoffs {
		if _, ok := mains[o.Dir]; !ok {
			mains[o.Dir], _ = worktree.Main(o.Dir)
		}
	}
	var h *board.Handoff
	var waiting []string
	// One update decides and drops the handoff, so of two merges landing at
	// once exactly one sees the repo's batch complete.
	if err := f.Store.Update(func(b *board.Board) error {
		if h = b.Handoffs[name]; h == nil {
			return nil
		}
		waiting = nil
		for n, o := range b.Handoffs {
			m, ok := mains[o.Dir]
			if !ok { // handed off since the read above
				m, _ = worktree.Main(o.Dir)
			}
			if n != name && m == mains[h.Dir] {
				waiting = append(waiting, n)
			}
		}
		setHandoff(b, name, nil)
		return nil
	}); err != nil || h == nil {
		if err != nil {
			logx.For("fleet").Warn("CI handoff not ended", "agent", name, "err", err)
		}
		return ""
	}
	slices.Sort(waiting)
	grant := ""
	switch {
	case len(waiting) > 0:
		text += fmt.Sprintf(" Still waiting on CI here: %s.", strings.Join(waiting, ", "))
	case h.Publish == "":
		text += " No other CI handoffs wait in this repo: the batch is in local main; push and release it as its may allows."
	default:
		grant = h.Publish
		what := "pushes main"
		if grant == PublishRelease {
			what = "pushes main and releases the batch"
		}
		text += " No other CI handoffs wait in this repo: fleet now " + what +
			" itself (may: " + grant + ") and reports when it is out; don't publish it yourself."
	}
	f.endHandoff(name, "done", text)
	return grant
}

// Published files how a batch's push or release went as name's report: a
// quiet done when it worked, blocked (and a wake) when not (ADR-276).
func (f *Fleet) Published(name, text string, err error) {
	if err != nil {
		f.fileReport(name, "blocked", text, true)
		return
	}
	f.fileReport(name, "done", text, false)
}

// HandoffBack ends name's handoff and sends the work back to the agent: CI
// went red, or the merge stopped on a conflict or a failed check. Only then
// does the handoff cost the agent a turn. A closed agent's goes to the
// admiral instead.
func (f *Fleet) HandoffBack(name, why, tail string) {
	text := "[fleet] " + why + ", so fleet did not merge your branch."
	if tail = strings.TrimSpace(tail); tail != "" {
		text += " Last lines:\n" + tail + "\n"
	}
	text += " Fix it, push, and report done again; fleet merges on green CI."
	err := f.onBoard(name)
	if err == nil {
		if f.Tell != nil {
			err = f.Tell(name, text)
		} else {
			_, err = f.Queue(name, text) // the one-shot CLI: no MCP reply to wait for
		}
	}
	if err != nil {
		f.endHandoff(name, "blocked", why+"; the agent could not be told ("+err.Error()+"), so the branch waits for you.")
		return
	}
	f.endHandoff(name, "progress", why+"; sent back to the agent.")
}

// HandoffStuck ends name's handoff and gives it to the admiral: no verdict
// came within HandoffMaxAge, or the merge could not run.
func (f *Fleet) HandoffStuck(name, why string) {
	f.endHandoff(name, "blocked", "CI handoff gave up: "+why+". Merge it with `fleet merge --queue <branch>` or send it back.")
}

// endHandoff drops the handoff and files the outcome as name's report.
func (f *Fleet) endHandoff(name, state, text string) {
	f.fileReport(name, state, text, state != "progress")
}

// fileReport drops name's handoff, if any, and files text as its report;
// wake also wakes the reader.
func (f *Fleet) fileReport(name, state, text string, wake bool) {
	if err := f.Store.Update(func(b *board.Board) error {
		setHandoff(b, name, nil)
		if a := b.Agents[name]; a != nil {
			a.Report = &board.Report{State: state, Summary: text, At: time.Now()}
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("CI handoff not ended", "agent", name, "err", err)
		return
	}
	logx.For("fleet").Info("CI handoff ended", "agent", name, "state", state)
	f.mailReport(name, state, text, wake)
}

// mailReport mails text as name's report to its report box; wake also
// wakes the reader. The board entry's Report is the caller's.
func (f *Fleet) mailReport(name, state, text string, wake bool) {
	up := f.ReportBox(name)
	m, err := f.Mail().ReportTo(name, up, state, text)
	if err != nil {
		logx.For("fleet").Warn("report not filed", "agent", name, "state", state, "err", err)
		return
	}
	if wake {
		f.wakeBox(up, m.ID, name, state, ReportLineTo(up, name, state, text))
	}
}

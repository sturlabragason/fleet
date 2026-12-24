package fleet

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/panels"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Close stops the agent and drops it from the board. Closing a leader
// leaves its members running and hands them back to the admiral (ADR-53).
func (f *Fleet) Close(name string) error {
	if strings.TrimSpace(name) == "" {
		// paneOf("") is the first agentless pane (an admiral), and
		// PluginDir(home, "") is every agent's plugins.
		return errors.New("agent name required")
	}
	if p := f.paneOf(name); p != "" {
		// The mark also tells the reaper an acp host's exit is not a death.
		if !f.claimClosing(name, time.Now()) {
			logx.For("fleet").Info("already closing", "agent", name)
			return nil
		}
		if f.isACP(name) {
			f.acpStop(name)
		}
		if err := f.KillPane(p); err != nil {
			f.markClosing(name, time.Time{})
			return err
		}
	}
	// After the kill, so a close that failed leaves the squad whole, and a
	// report that reached the leader while it died is still re-filed.
	f.disband(name)
	logx.For("fleet").Info("closed", "agent", name)
	f.forgetMail(name)
	f.forgetHook(name)
	if n, err := panels.DropOwner(f.Home, name); err != nil || n > 0 {
		logx.For("fleet").Info("dropped side pane panels", "agent", name, "n", n, "err", err)
	}
	if err := os.Remove(wrapMarker(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		logx.For("fleet").Warn("remove wrap marker", "agent", name, "err", err)
	}
	if err := os.RemoveAll(tools.PluginDir(f.Home, name)); err != nil {
		logx.For("fleet").Warn("remove plugin dir", "agent", name, "err", err)
	}
	// Prompts a failed acp host kept are listed in its transcript and the
	// dead-pane report; a closed agent has no next host to send them.
	if err := os.Remove(ACPPromptPath(f.Home, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		logx.For("fleet").Warn("acp: remove prompt file", "agent", name, "err", err)
	}
	team := ""
	if f.Teams != nil {
		team, _ = f.Teams.Of(name)
		if err := f.Teams.DropAgent(name); err != nil {
			logx.For("fleet").Warn("drop team membership", "agent", name, "err", err)
		}
	}
	var wt *board.Worktree
	var run board.Agent
	// Both before the close forgets the squad; a leader that has closed
	// takes no hand-over.
	leader, owner, outcome := f.ReportsTo(name), "", ""
	box := f.ReportBox(name)
	err := f.Store.Update(func(b *board.Board) error {
		a, ok := b.Agents[name]
		if !ok {
			return fmt.Errorf("no agent %q", name)
		}
		run = *a
		wt, owner, outcome = a.Worktree, a.Owner(), sessionOutcome(a)
		// Kept so a send can resume it with its card (ADR-95); without a
		// session there is nothing to resume.
		if a.SessionID != "" {
			b.AddClosed(a, team, time.Now())
		}
		delete(b.Agents, name)
		return nil
	})
	if err == nil {
		f.queueHand(name, leader, f.liveOwner(owner))
		f.closeItems(name, owner, run.Report)
		f.sessionEnd(name, outcome)
		f.recordRun(run, box, time.Now())
		status.ForgetSent(f.Home, name)
		dropMergedRemote(name, wt)
	}
	return err
}

// dropMergedRemote deletes a closed agent's pushed fleet/ branch from the
// remote once it is merged into main, so CI branches don't pile up on the
// remote (ADR-87). The local branch and worktree stay (§4).
func dropMergedRemote(name string, wt *board.Worktree) {
	if wt == nil || wt.Branch == "" {
		return
	}
	dir := wt.Repo
	if dir == "" {
		dir = wt.Path
	}
	if dir == "" {
		return
	}
	ok, err := worktree.DeleteMergedRemote(dir, wt.Branch)
	switch {
	case err != nil:
		logx.For("fleet").Warn("remote branch not deleted", "agent", name, "branch", wt.Branch, "err", err)
	case ok:
		logx.For("fleet").Info("deleted merged remote branch", "agent", name, "branch", wt.Branch)
	}
}

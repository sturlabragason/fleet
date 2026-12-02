package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/update"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// mergeHandoff is `fleet merge --handoff <agent>` (ADR-267), one CI poll of
// the branch a done agent handed over: green merges it with the queue and
// tells the reader, red sends the failing log tail back to the agent, and
// anything else waits for the next poll until fleet.HandoffMaxAge.
func mergeHandoff(ctx context.Context, name string) error {
	f, err := openFleet()
	if err != nil {
		return fail(err)
	}
	hp := f.Handoff(name)
	if hp == nil {
		return nil
	}
	h := *hp
	head, pushed := worktree.Pushed(h.Dir, h.Branch)
	switch {
	case worktree.Merged(h.Dir, h.Head):
		f.HandoffMerged(name, fmt.Sprintf("[fleet] %s is already in local main.", h.Branch))
		return nil
	case !pushed || head != h.Head:
		f.HandoffBack(name, h.Branch+" moved after the handoff (new commits, or not pushed as it is)", "")
		return nil
	}
	gh, err := companion.Find(update.GH)
	if err != nil {
		return handoffWait(f, name, h.Since, "CI status needs gh: "+err.Error())
	}
	why, failed := ciState(ctx, gh, h.Dir, h.Branch, h.Head)
	switch {
	case failed != 0:
		f.HandoffBack(name, why, failedLog(ctx, gh, h.Dir, failed))
		return nil
	case why == ciNoRun && time.Since(h.Since) > fleet.HandoffNoRun:
		f.HandoffBack(name, "no CI run started on "+h.Branch+" within "+fleet.HandoffNoRun.String()+
			"; run the changed packages' tests yourself and `fleet merge` it", "")
		return nil
	case why != "":
		logx.For("handoff").Debug("CI handoff waits", "agent", name, "why", why)
		return handoffWait(f, name, h.Since, why)
	}
	cfg, err := repoConfig(h.Dir)
	if err != nil {
		return handoffWait(f, name, h.Since, err.Error())
	}
	items, err := worktree.OrderQueue(h.Dir, []string{h.Branch})
	if err != nil {
		return handoffWait(f, name, h.Since, err.Error())
	}
	f.HandoffLease(name, fleet.HandoffMergeLease)
	res, err := runQueue(ctx, h.Dir, items, cfg.MergeCheck, cfg)
	switch {
	case res != nil && slices.Contains(res.Merged, h.Branch):
		text := fmt.Sprintf("[fleet] CI green on %.7s; merged %s into local %s at %.7s.", h.Head, h.Branch, res.Base, res.Tip)
		if _, derr := worktree.DeleteMergedRemote(h.Dir, h.Branch); derr != nil {
			text += " Its remote branch was not deleted: " + derr.Error() + "."
		}
		f.HandoffMerged(name, text)
	case res != nil && len(res.Ejected) > 0:
		f.HandoffBack(name, "CI was green but the merge stopped: "+res.Ejected[0].Reason, "")
	default: // main moved or is dirty: the next poll tries again
		f.HandoffLease(name, 0)
		why := "nothing landed"
		if err != nil {
			why = err.Error()
		}
		return handoffWait(f, name, h.Since, "merge did not run: "+why)
	}
	return nil
}

// handoffWait leaves the handoff for the next poll, or gives it to the
// admiral once it is older than fleet.HandoffMaxAge.
func handoffWait(f *fleet.Fleet, name string, since time.Time, why string) error {
	if time.Since(since) > fleet.HandoffMaxAge {
		f.HandoffStuck(name, why+" after "+fleet.HandoffMaxAge.String())
	}
	return nil
}

// failedLog is the tail of a failed run's failed steps, for the agent.
func failedLog(ctx context.Context, gh companion.Tool, dir string, id int64) string {
	run := strconv.FormatInt(id, 10)
	out, err := gh.Run(ctx, companion.Opts{Dir: dir, Timeout: time.Minute}, "run", "view", run, "--log-failed")
	if err != nil {
		return "(failed log unreadable: " + err.Error() + "; see `gh run view " + run + " --log-failed`)"
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) > queueTail {
		lines = lines[len(lines)-queueTail:]
	}
	return strings.Join(lines, "\n")
}

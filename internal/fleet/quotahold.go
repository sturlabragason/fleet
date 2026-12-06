package fleet

import (
	"context"
	"slices"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/schedule"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Quota holds from the resident poll (ADR-307). A burn profile's tool that
// refuses a model group for quota (agy's "Third-party quota reached ...
// Resets in 4h30m24s") holds the group in burn.ExhaustedFile until the
// stated reset, at the turn it happens; a burn agent it stopped is closed and
// its untouched worktree removed, so its task goes back to the burn queue
// without a no-report wake. A lapsed hold starts a burn tick at once.

// holdCheckEvery is how often the resident poll looks for lapsed holds.
const holdCheckEvery = time.Minute

// quotaStop is an agent its tool stopped for quota.
type quotaStop struct {
	name, key string
	hold      burn.Hold
	burnAgent bool
	wt        *board.Worktree
}

// quotaStopped reports whether agent a went idle (prev to next) on its burn
// profile's quota notice. A burn agent it finds gets no open-items nudge or
// no-report wake: stopForQuota closes it.
func (f *Fleet) quotaStopped(a *board.Agent, prev, next string, now time.Time) (quotaStop, bool) {
	if next == prev || next != string(status.Idle) {
		return quotaStop{}, false
	}
	until, reason, ok := burn.QuotaNotice(a.LastLine, now)
	if !ok {
		return quotaStop{}, false
	}
	cfg := f.livePrefs().Burn()
	if !slices.Contains(cfg.Profiles, a.Profile) {
		return quotaStop{}, false
	}
	q := quotaStop{
		name:      a.Name,
		key:       burn.HoldKey(a.Profile, burn.GroupOf(a.Model, cfg.ForProfile(a.Profile))),
		hold:      burn.Hold{Until: until, Reason: reason, Agent: a.Name},
		burnAgent: burn.IsBurnAgent(a.Name) && !cfg.DryRun,
		wt:        a.Worktree,
	}
	if q.burnAgent {
		a.NoReportTold = now
	}
	return q, true
}

// stopForQuota records q's hold and, for a burn agent, closes it and removes
// its worktree and branch when they hold no work.
func (f *Fleet) stopForQuota(q quotaStop) {
	log := logx.For("burn")
	if err := burn.SetHolds(f.Home, burn.Holds{q.key: q.hold}); err != nil {
		log.Warn("quota hold not saved", "agent", q.name, "err", err)
	}
	log.Info("quota hold", "agent", q.name, "group", q.key, "until", q.hold.Until, "reason", q.hold.Reason)
	if !q.burnAgent {
		return
	}
	if err := f.Close(q.name); err != nil {
		log.Warn("quota-stopped burn agent not closed", "agent", q.name, "err", err)
		return
	}
	if q.wt == nil || q.wt.Repo == "" || q.wt.Path == "" {
		return
	}
	// Prune refuses a dirty tree and keeps a branch with commits (branch -d),
	// so only an untouched one goes and DropPendingReview requeues its task.
	for _, r := range worktree.Prune(q.wt.Repo, []worktree.Entry{{Path: q.wt.Path, Branch: q.wt.Branch, Prunable: true}}) {
		log.Info("quota-stopped burn agent closed", "agent", q.name, "worktree_removed", r.Removed, "branch_deleted", r.Branch != "", "err", r.Err)
	}
}

// kickLapsedHolds starts a burn tick as soon as a quota hold ends, so the
// burn does not wait for the next timer tick, while the burn timer is on.
func (f *Fleet) kickLapsedHolds(now time.Time) {
	if ok, _ := f.claimStamp("burn-holds", now, holdCheckEvery); !ok {
		return
	}
	gone, err := burn.TakeLapsed(f.Home, now)
	if err != nil {
		logx.For("burn").Warn("lapsed holds not cleared", "err", err)
	}
	if len(gone) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Burn switched off since the hold began: the hold only goes.
	if len(f.livePrefs().Burn().Profiles) == 0 || !schedule.UnitActive(ctx, burn.TimerUnit) {
		logx.For("burn").Info("quota hold ended; burn timer off, no tick", "holds", gone)
		return
	}
	if err := schedule.StartUnit(ctx, burn.TickUnit); err != nil {
		logx.For("burn").Warn("burn tick after hold not started", "holds", gone, "err", err)
		return
	}
	logx.For("burn").Info("burn tick after hold", "holds", gone)
}

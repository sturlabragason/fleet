package burn

import (
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/runs"
)

// Planner guards (ADR-190). A burn only spends quota that would otherwise
// expire unused at the weekly reset; the user's own work always comes first.
// Fleet repeats the window gate at spawn, queue and run time
// (internal/fleet/burnguard.go), so a bug here cannot pass both.

// KillPlan is one running burn agent the tick closes: its account fell to
// the reserve floor.
type KillPlan struct {
	Agent   string `json:"agent"`
	Profile string `json:"profile"`
	Reason  string `json:"reason"`
	Closed  bool   `json:"closed,omitempty"`
	Error   string `json:"error,omitempty"`
}

// BurnEffort is the effort every burn agent runs at: the smartest setting,
// with subagents (pinned rule, 2026-12-06). A review-only card still keeps
// it from merging (donegate.mayMerge).
const BurnEffort = "pro"

// floorBreach is the first of q's windows (5h, weekly or any other kind)
// that leaves no more than reserve percent, skipping windows that have
// already reset (their reading is stale and the quota is back).
func floorBreach(q Quota, reserve float64, now time.Time) (Window, bool) {
	for _, w := range q.Windows {
		if !w.ResetAt.IsZero() && !w.ResetAt.After(now) {
			continue
		}
		if w.RemainingPct <= reserve {
			return w, true
		}
	}
	return Window{}, false
}

// floorKills lists the live burn agents on profile's group to close because
// the account crossed the reserve floor.
func floorKills(in PlanInput, profile, model string, groupModels map[string]string, reason string) []KillPlan {
	var out []KillPlan
	for _, a := range in.Active {
		if a.Live && IsBurnAgent(a.Name) && a.Profile == profile && inGroup(a.Model, model, groupModels) {
			out = append(out, KillPlan{Agent: a.Name, Profile: profile, Reason: reason})
		}
	}
	return out
}

// profileInUse is why the user's own work rules out burning profile now: a
// non-burn agent working on it, or one that worked on it within idle.
func profileInUse(in PlanInput, profile string) string {
	idle := in.Config.IdleBefore
	for _, a := range in.Active {
		if a.Profile != profile || IsBurnAgent(a.Name) {
			continue
		}
		if a.Working || (!a.Since.IsZero() && in.Now.Sub(a.Since) < idle) {
			return fmt.Sprintf("profile in use by %s", a.Name)
		}
	}
	for _, r := range in.Runs {
		if r.Profile == profile && !IsBurnAgent(r.Name) && in.Now.Sub(r.Closed) < idle {
			return fmt.Sprintf("profile used by %s within %s", r.Name, idle)
		}
	}
	return ""
}

// usedRecently is why the account's quota readings show the user's own use:
// its 5-hour window has started (a reset ahead) and is no longer full. Burns
// are capped at one run per window and this runs before the first, so any
// use there is the user's, inside or outside fleet. A profile that burns its
// 5-hour window (quota_window = "5h") skips this.
func usedRecently(q Quota, primaryKind string, now time.Time) string {
	if primaryKind == "5h" {
		return ""
	}
	for _, w := range q.Windows {
		if w.Kind == "5h" && w.ResetAt.After(now) && w.RemainingPct < 100 {
			return fmt.Sprintf("account used in its current 5h window (%.0f%% left)", w.RemainingPct)
		}
	}
	return ""
}

// burnedThisWindow is why profile's group already had its one burn run of
// this weekly window (opened at opened): a burn agent of it on the board or
// in the run ledger created since then.
func burnedThisWindow(in PlanInput, profile, model string, groupModels map[string]string, opened time.Time) string {
	for _, a := range in.Active {
		if IsBurnAgent(a.Name) && a.Profile == profile && inGroup(a.Model, model, groupModels) && !a.Created.Before(opened) {
			return "already burned this window (" + a.Name + ")"
		}
	}
	for _, r := range in.Runs {
		if IsBurnAgent(r.Name) && r.Profile == profile && inGroup(r.Model, model, groupModels) && !r.Created.Before(opened) {
			return "already burned this window (" + r.Name + ")"
		}
	}
	return ""
}

// ranBefore names the burn agents with any run in the ledger. Their task is
// never respawned, whatever the run did: 0 calls, a crash or a refusal.
func ranBefore(rs []runs.Record) map[string]bool {
	out := map[string]bool{}
	for _, r := range rs {
		if IsBurnAgent(r.Name) {
			out[r.Name] = true
		}
	}
	return out
}

// burnArgs are the launch args that put profile's tool at its maximum
// reasoning effort: [burn.<profile>] args, else "--effort max" for Claude.
func burnArgs(profile, reader string, pcfg prefs.BurnProfile) []string {
	if len(pcfg.Args) > 0 {
		return pcfg.Args
	}
	if reader == "ai-usagebar" || strings.HasPrefix(strings.ToLower(profile), "claude") {
		return []string{"--effort", "max"}
	}
	return nil
}

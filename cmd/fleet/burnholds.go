package main

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// quotaScanLines is how much of an idle burn agent's pane is searched for
// its tool's quota notice; the notice is on the last screen when it stops.
const quotaScanLines = 40

// burnQuotaHolds finds idle burn agents whose tool stopped them with a
// "quota reached" notice, holds their model group until the stated reset and,
// on a live tick, reports each one blocked with the notice. It returns the
// holds in force and the agents found, which no longer take a burn slot.
func burnQuotaHolds(f *fleet.Fleet, cfg prefs.Burn, agents []*board.Agent, now time.Time) (burn.Holds, map[string]bool) {
	holds := burn.ReadHolds(f.Home, now)
	found := burn.Holds{}
	stopped := map[string]bool{}
	for _, a := range agents {
		if !burn.IsBurnAgent(a.Name) || a.Status == "working" || a.Status == "starting" ||
			!slices.Contains(cfg.Profiles, a.Profile) || (a.Report != nil && a.Report.State == "done") {
			continue
		}
		if burn.QuotaBlocked(a.Report) {
			continue // reported on an earlier tick; ActiveFromBoard frees its slot
		}
		screen, err := f.Peek(a.Name, quotaScanLines)
		if err != nil {
			continue // no pane to read: nothing to find
		}
		until, reason, ok := burn.ParseQuotaReached(screen, now)
		if !ok {
			continue
		}
		group := burn.GroupOf(a.Model, cfg.ForProfile(a.Profile))
		h := burn.Hold{Until: until, Reason: reason, Agent: a.Name}
		holds[burn.HoldKey(a.Profile, group)], found[burn.HoldKey(a.Profile, group)] = h, h
		stopped[a.Name] = true
		if cfg.DryRun {
			continue
		}
		label := a.Profile
		if group != "" {
			label += "/" + group
		}
		msg := fmt.Sprintf("%s for %s: %q. Burn skips %s until %s.", burn.QuotaBlockedPrefix, label, reason, label, until.Local().Format("15:04 Mon"))
		if _, err := f.Report(a.Name, "blocked", msg); err != nil {
			fmt.Fprintf(os.Stderr, "fleet burn: warning: report %s blocked: %v\n", a.Name, err)
		}
	}
	if len(found) > 0 {
		if err := burn.SetHolds(f.Home, found); err != nil {
			fmt.Fprintf(os.Stderr, "fleet burn: warning: %v\n", err)
		}
	}
	return holds, stopped
}

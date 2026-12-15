package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/ui"
	"github.com/sturlabragason/fleet/internal/watch"
)

// hudOption is the pane option the ghost overview sets on a dived agent's
// pane; the border shows it while tmux zooms the pane (hudMark, ADR-342).
const hudOption = "@fleet_hud"

// BootChecks are the ghost boot's lines (ADR-342): checks fleet already
// does, from local state only, so the boot never waits on the network.
func (b *backend) BootChecks() []ui.BootCheck {
	now := time.Now()
	out := []ui.BootCheck{{Name: "tmux", Value: "socket " + fleet.Socket, Level: ui.BootOK}}
	if !b.enabled {
		out[0] = ui.BootCheck{Name: "tmux", Value: "outside the fleet server", Level: ui.BootStale}
	}
	if watch.Live(b.f.Home, now) {
		out = append(out, ui.BootCheck{Name: "watcher", Value: "live", Level: ui.BootOK})
	} else {
		out = append(out, ui.BootCheck{Name: "watcher", Value: "not running", Level: ui.BootStale})
	}
	if bd, err := b.f.Store.LoadChecked(); err != nil {
		out = append(out, ui.BootCheck{Name: "board", Value: "unreadable", Level: ui.BootFail})
	} else {
		out = append(out, ui.BootCheck{Name: "board", Value: strconv.Itoa(len(bd.Agents)) + " agents", Level: ui.BootOK})
	}
	out = append(out, quotaCheck(capacity.Load(b.f.Home), now), b.mapCheck())
	if n := b.f.UnreadReports(); n > 0 {
		out = append(out, ui.BootCheck{Name: "reports", Value: strconv.Itoa(n) + " unread", Level: ui.BootInfo})
	} else {
		out = append(out, ui.BootCheck{Name: "reports", Value: "none unread", Level: ui.BootOK})
	}
	return out
}

// quotaCheck is the fullest limit window fleet last read, or the account a
// usage limit holds.
func quotaCheck(st capacity.State, now time.Time) ui.BootCheck {
	for acct, ep := range st.Limited {
		if ep.Until.After(now) {
			return ui.BootCheck{Name: "quota", Value: acct + " limited until " + ep.Until.Format("15:04"), Level: ui.BootFail}
		}
	}
	var top capacity.Window
	name := ""
	for n, m := range st.Meters {
		for _, w := range m.Windows {
			if name == "" || w.Used > top.Used {
				top, name = w, n
			}
		}
	}
	if name == "" {
		return ui.BootCheck{Name: "quota", Value: "no readings", Level: ui.BootInfo}
	}
	val := fmt.Sprintf("%s %s %.0f%%", name, top.Kind, top.Used)
	if left := capacity.Left(top.Reset, now); left != "" {
		val += " · " + left
	}
	return ui.BootCheck{Name: "quota", Value: val, Level: []int{ui.BootOK, ui.BootStale, ui.BootFail}[capacity.Level(top.Used)]}
}

// mapCheck is the code map of the repo the overview runs in (ADR-165):
// local git only.
func (b *backend) mapCheck() ui.BootCheck {
	dir, err := os.Getwd()
	if err != nil {
		return ui.BootCheck{Name: "code map", Value: "no dir", Level: ui.BootInfo}
	}
	if b.ctx == nil {
		return ui.BootCheck{Name: "code map", Value: "not checked", Level: ui.BootInfo}
	}
	ctx, cancel := context.WithTimeout(b.ctx, 2*time.Second)
	defer cancel()
	_, err = graph.Fresh(ctx, b.f.Home, dir)
	switch {
	case err == nil:
		return ui.BootCheck{Name: "code map", Value: "fresh", Level: ui.BootOK}
	case errors.Is(err, graph.ErrStale):
		return ui.BootCheck{Name: "code map", Value: "stale", Level: ui.BootStale}
	}
	return ui.BootCheck{Name: "code map", Value: "none for this dir", Level: ui.BootInfo}
}

// SetHUD sets name's HUD: CTX, squad, leader and since when it runs. Its
// status comes live from @fleet_status in the border format.
func (b *backend) SetHUD(name string) error {
	if !b.enabled {
		return nil
	}
	a := b.f.Store.Load().Agents[name]
	if a == nil || a.PaneID == "" {
		return nil
	}
	var parts []string
	if b.f.Profiles[a.Profile].Can(tools.CapContextFill) {
		if used, mx, ok := supervisor.Fill(supervisor.CopilotHome(), a.SessionID); ok {
			parts = append(parts, "ctx "+strconv.Itoa(supervisor.Pct(used, mx))+"%")
		}
	}
	if t := b.Teams()[name].Team; t != "" {
		parts = append(parts, "squad "+t)
	}
	lead := a.LeadBy
	if lead == "" {
		lead = "admiral"
	}
	parts = append(parts, "lead "+lead)
	if !a.Created.IsZero() {
		parts = append(parts, "since "+a.Created.Format("15:04"))
	}
	hud := strings.ReplaceAll(strings.Join(parts, " · "), "#", "")
	if err := b.f.T.SetPaneOption(a.PaneID, hudOption, hud); err != nil {
		return fmt.Errorf("set hud on %s: %w", name, err)
	}
	return nil
}

// clearHUD drops every HUD: the classic look has none.
func (b *backend) clearHUD() {
	if !b.enabled {
		return
	}
	out, err := b.f.T.Run("list-panes", "-a", "-F", "#{pane_id} #{"+hudOption+"}")
	if err != nil {
		logx.For("ui").Warn("list panes for hud", "err", err)
		return
	}
	for l := range strings.SplitSeq(out, "\n") {
		if pane, hud, _ := strings.Cut(l, " "); hud != "" {
			_ = b.f.T.UnsetPaneOption(pane, hudOption) // a pane gone meanwhile has no HUD left
		}
	}
}

// Gauges feeds the ghost header (ADR-342): slots in use and the quota
// windows the usage readers last saved. It only reads the cache.
func (b *backend) Gauges() ui.Gauges {
	busy, limit := b.f.Slots()
	return ui.Gauges{Busy: busy, Limit: limit, Meters: capacity.Load(b.f.Home).Meters}
}

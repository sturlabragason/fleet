package main

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/ui"
)

func (b *backend) SupCtx() (string, string) {
	if !b.enabled {
		return "", ""
	}
	b.syncAdmiralProfile()
	b.syncOtherCtx()
	b.syncRemote()
	used, limit, ok := supervisor.CurrentFill(b.f.Home, b.f.T, mainTarget())
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%d%%", supervisor.Pct(used, limit)), supervisor.BandFill(used, limit)
}

func (b *backend) SetSupCtx(label, color string) error {
	if !b.enabled {
		return nil
	}
	pane, err := supervisor.FindPane(b.f.T, mainTarget())
	if err != nil {
		return nil //nolint:nilerr // no admiral, nothing to colour
	}
	if label == "" {
		b.f.T.Run("set-option", "-p", "-u", "-t", pane, "@fleet_ctx")
		_, err = b.f.T.Run("set-option", "-p", "-u", "-t", pane, "@fleet_ctx_color")
		return err
	}
	b.f.T.SetPaneOption(pane, "@fleet_ctx_color", color)
	return b.f.T.SetPaneOption(pane, "@fleet_ctx", label)
}

func (b *backend) ResetSup() error { return cmdAdmiralAct(b.f, []string{"reset"}) }

// PickProfile opens the admiral profile picker popup (the overview's P).
func (b *backend) PickProfile() error { return cmdAdmiralAct(b.f, []string{"pick"}) }

// Admirals lists the admirals with their colours (the overview's owner chips).
func (b *backend) Admirals() []ui.AdmiralInfo {
	return b.admirals(func() ([]tmux.PaneInfo, error) { return b.f.T.ListPanes(fleet.Session + ":") })
}

// admirals is Admirals with the pane list read by panes.
func (b *backend) admirals(panes func() ([]tmux.PaneInfo, error)) []ui.AdmiralInfo {
	var out []ui.AdmiralInfo
	for _, n := range b.f.AdmiralNames() {
		prof := b.f.Prefs.AdmiralProfile()
		if a, ok := supervisor.Find(b.f.Home, n); ok && a.Profile != "" {
			prof = a.Profile
		} else if s, ok := supervisor.LoadOf(b.f.Home, n); ok && s.Profile != "" {
			prof = s.Profile
		}
		out = append(out, ui.AdmiralInfo{Name: n, Profile: prof, Color: theme.AdmiralColor(supervisor.Slot(b.f.Home, n))})
	}
	b.syncOwners(len(out) > 1, panes)
	return out
}

func (b *backend) BadgeBy() string { return b.f.BadgeBy() }

// PickOwner opens the hand-over menu for agent (the overview's O).
func (b *backend) PickOwner(agent string) error { return ownerMenu(b.f, agent) }

// syncOwners tags each agent pane with its owner's chip for the wall border
// while several admirals exist, and clears the tags when only one is left.
// Only changes reach tmux.
func (b *backend) syncOwners(multi bool, list func() ([]tmux.PaneInfo, error)) {
	if !b.enabled {
		return
	}
	panes, err := list()
	if err != nil {
		return
	}
	ag := b.f.Store.Load().Agents
	names := b.f.AdmiralNames()
	ini := ui.OwnerInitials(names)
	if b.owners == nil {
		b.owners = map[string]string{}
	}
	for _, p := range panes {
		if p.Agent == "" || p.Role == "sup" || p.Role == "ov" {
			continue
		}
		want := ""
		if a, ok := ag[p.Agent]; ok && multi {
			want = ini[a.Owner()] + "|" + theme.AdmiralColor(supervisor.Slot(b.f.Home, a.Owner()))
		}
		if b.owners[p.ID] == want {
			continue
		}
		b.owners[p.ID] = want
		if want == "" {
			b.f.T.UnsetPaneOption(p.ID, "@fleet_owner")
			b.f.T.UnsetPaneOption(p.ID, "@fleet_owner_color")
			continue
		}
		txt, col, _ := strings.Cut(want, "|")
		b.f.T.SetPaneOption(p.ID, "@fleet_owner", txt)
		b.f.T.SetPaneOption(p.ID, "@fleet_owner_color", col)
	}
}

// syncAdmiralProfile keeps the admiral border's profile in step with
// session.json; tmux is only touched when the profile changed.
func (b *backend) syncAdmiralProfile() {
	s, ok := supervisor.Load(b.f.Home)
	if !ok || s.Profile == "" || s.Profile == b.supProf {
		return
	}
	pane, err := supervisor.FindPane(b.f.T, mainTarget())
	if err != nil {
		return
	}
	if b.f.T.SetPaneOption(pane, "@fleet_admiral_profile", s.Profile) == nil {
		b.supProf = s.Profile
	}
}

// syncOtherCtx keeps the context meter and profile on every other admiral's
// border current; main's go through SupCtx and SetSupCtx.
func (b *backend) syncOtherCtx() {
	for _, a := range supervisor.Admirals(b.f.Home) {
		pane, err := supervisor.FindPaneOf(b.f.T, mainTarget(), a.Name)
		if err != nil {
			continue
		}
		var prof string
		if s, ok := supervisor.LoadOf(b.f.Home, a.Name); ok {
			prof = s.Profile
		}
		var ctx, color string
		if used, limit, ok := supervisor.CurrentFillOf(b.f.Home, b.f.T, mainTarget(), a.Name); ok {
			ctx, color = fmt.Sprintf("%d%%", supervisor.Pct(used, limit)), supervisor.BandFill(used, limit)
		}
		want := prof + "|" + ctx + "|" + color
		if b.otherCtx[pane] == want {
			continue // like syncOwners: only changes reach tmux
		}
		if b.otherCtx == nil {
			b.otherCtx = map[string]string{}
		}
		b.otherCtx[pane] = want
		if prof != "" {
			b.f.T.SetPaneOption(pane, "@fleet_admiral_profile", prof)
		}
		if ctx == "" {
			b.f.T.UnsetPaneOption(pane, "@fleet_ctx")
			continue
		}
		b.f.T.SetPaneOption(pane, "@fleet_ctx_color", color)
		b.f.T.SetPaneOption(pane, "@fleet_ctx", ctx)
	}
}

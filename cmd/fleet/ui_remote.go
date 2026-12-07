package main

import (
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/theme"
)

// rcEvery is how often the admiral borders' Remote Control state is re-read:
// each read globs the claude profile's sessions dir.
const rcEvery = 10 * time.Second

// syncRemote shows each admiral's Remote Control link on its border, "rc on"
// or "rc off" (ADR-309), for admirals [admiral] remote_control names. Only
// changes reach tmux.
func (b *backend) syncRemote() {
	if time.Since(b.rcAt) < rcEvery {
		return
	}
	b.rcAt = time.Now()
	if b.rc == nil {
		b.rc = map[string]string{}
	}
	for _, n := range b.f.AdmiralNames() {
		pane, err := supervisor.FindPaneOf(b.f.T, mainTarget(), n)
		if err != nil {
			continue
		}
		st := b.f.AdmiralRemote(n)
		if b.rc[pane] == st {
			continue
		}
		b.rc[pane] = st
		if st == "" {
			b.f.T.UnsetPaneOption(pane, "@fleet_rc")
			continue
		}
		color := theme.Error
		if st == fleet.RemoteOn {
			color = theme.Working
		}
		b.f.T.SetPaneOption(pane, "@fleet_rc_color", color)
		b.f.T.SetPaneOption(pane, "@fleet_rc", st)
	}
}

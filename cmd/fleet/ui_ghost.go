package main

import (
	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/ui"
)

// Gauges feeds the ghost header (ADR-342): slots in use and the quota
// windows the usage readers last saved. It only reads the cache.
func (b *backend) Gauges() ui.Gauges {
	busy, limit := b.f.Slots()
	return ui.Gauges{Busy: busy, Limit: limit, Meters: capacity.Load(b.f.Home).Meters}
}

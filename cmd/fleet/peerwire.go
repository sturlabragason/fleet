package main

import (
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer"
)

// openPeer gives f the fleet-to-fleet store (ADR-115). A store that does
// not open leaves f.Peer() nil: the admiral tools then say how to pair, and
// nothing pumps.
func openPeer(f *fleet.Fleet) {
	st, err := peer.Open(f.Home)
	if err != nil || st == nil {
		logx.For("peer").Debug("store not open", "err", err)
		return
	}
	f.SetPeer(st)
}

package main

import (
	"context"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/peer"
)

const peerUsageLines = `  fleet peer invite|join|accept|ls|inbox|send|approvals|approve|deny|sync|revoke|rotate|whoami ...
                                            talk to another person's fleet through a relay: pair once with
                                            an invite token, then send text (and files, after you approve);
                                            fleet peer help for the details (ADR-115)
`

// insertBefore puts lines before the usage line that starts with at, or at
// the end when there is none.
func insertBefore(u, at, lines string) string {
	if i := strings.Index(u, "\n"+at); i >= 0 {
		return u[:i+1] + lines + u[i+1:]
	}
	return u + "\n" + strings.TrimSuffix(lines, "\n")
}

// taintedCmd are the commands a tainted admiral's own pane may not run
// (ADR-116 a): the CLI twins of the MCP tools the taint gate refuses.
var taintedCmd = map[string]bool{
	"spawn": true, "adopt": true, "send": true, "close": true, "kill": true, "takeover": true,
	"team": true, "admiral": true, "mail": true, "access": true, "note": true, "prune": true, "config": true,
	"worktrees": true, "branches": true,
}

// Peer is the fleet-to-fleet store behind the remote inbox (ADR-115).
func (b *backend) Peer() fleet.PeerStore          { return b.f.Peer() }
func (b *backend) RemoteUnreadBy() map[string]int { return b.f.RemoteUnreadBy() }

// Taints and ClearTaint are the taint gate on the board (ADR-116 a): the
// overview is the user, so it clears directly.
func (b *backend) Taints() map[string]peer.Taint { return peer.Taints(b.f.Home) }
func (b *backend) ClearTaint(admiral string) error {
	return peer.ClearTaint(b.f.Home, admiral)
}

func init() {
	register(extension{
		Name:     "peer",
		Commands: map[string]func([]string) error{"peer": cmdPeer},
		Usage:    func(u string) string { return insertBefore(u, "  fleet report [--as NAME]", peerUsageLines) },
		Before: func(home, cmd string) error {
			if taintedCmd[cmd] {
				return peer.TaintGate(context.Background(), home, cmd)
			}
			return nil
		},
		// No untainted server from a tainted admiral's pane (ADR-116 a).
		MCP: func(f *fleet.Fleet, admiral, agent string) error {
			return peer.TaintMCP(context.Background(), f.Home, admiral, agent)
		},
		// The remote inbox, its badge and remote wakes (ADR-115).
		Open: openPeer,
		// Remote mail, while no other process pumps (ADR-115).
		UI: func(ctx context.Context, f *fleet.Fleet) { f.RunPeerPump(ctx) },
	})
}

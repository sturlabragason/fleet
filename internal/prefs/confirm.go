package prefs

import (
	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Confirm is [confirm] <key>: whether the gate named key asks the user
// first. Keys: close (fleet_close, fleet_team close; ADR-221), prune
// (fleet_worktrees and fleet_branches prune) and connect (fleet_admiral_add
// client=claude-desktop; ADR-222). Read live on every call, so a change
// applies at once. A missing or unreadable file, or a missing key, keeps the
// gate on.
func Confirm(key string) bool {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		logx.For("prefs").Debug("confirm: config unreadable; asking", "key", key, "path", path, "err", err)
		return true
	}
	if v, ok := conf.Bool(d["confirm"], key); ok {
		return v
	}
	return true
}

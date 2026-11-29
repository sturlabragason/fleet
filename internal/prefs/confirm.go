package prefs

import (
	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/logx"
)

// ConfirmClose is [confirm] close: whether fleet_close and fleet_team close
// ask the user first (ADR-221). Read live on every call, so a change applies
// at once. A missing or unreadable file, or a missing key, keeps the gate on.
func ConfirmClose() bool {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		logx.For("prefs").Debug("confirm close: config unreadable; asking", "path", path, "err", err)
		return true
	}
	if v, ok := conf.Bool(d["confirm"], "close"); ok {
		return v
	}
	return true
}

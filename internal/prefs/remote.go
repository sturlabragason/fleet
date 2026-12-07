package prefs

import (
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

// allAdmirals in admiralRC turns Remote Control on for every admiral.
const allAdmirals = "*"

// applyRemoteControl reads [admiral] remote_control: true for every
// admiral, or a list of admiral names (ADR-309).
func applyRemoteControl(sec map[string]conf.Value) []string {
	if on, ok := conf.Bool(sec, "remote_control"); ok {
		if on {
			return []string{allAdmirals}
		}
		return nil
	}
	var out []string
	for _, n := range conf.List(sec, "remote_control") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// RemoteControl reports whether admiral adm starts with Claude Code's Remote
// Control on (ADR-309). Only a claude admiral acts on it.
func (p *Prefs) RemoteControl(adm string) bool {
	if p == nil {
		return false
	}
	return slices.Contains(p.admiralRC, allAdmirals) || slices.Contains(p.admiralRC, adm)
}

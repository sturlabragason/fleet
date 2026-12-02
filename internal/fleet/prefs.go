package fleet

import (
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// Live settings (DESIGN §7, §7a, ADR-44). max_working and the [memory]
// guard are read from config.toml on every use, the way agent_mail is
// (ADR-34), so the user can retune a running fleet -- the overview, the
// admiral's MCP server, an agent -- without restarting anything. A file
// that no longer parses keeps the values loaded at start.
func (f *Fleet) livePrefs() *prefs.Prefs {
	p, err := prefs.Load()
	if err != nil {
		logx.For("fleet").Debug("config.toml; keeping the settings loaded at start", "err", err)
		return f.Prefs
	}
	return p
}

// MaxWorking is the current max_working: how many agents may work at once
// before a spawn queues, 0 = no cap. With max_working_auto set it is the
// live machine estimate under that ceiling instead (ADR-273).
func (f *Fleet) MaxWorking() int { return f.workCap(f.livePrefs()) }

// MemPrefs is the current [memory] section: the RAM guard settings.
func (f *Fleet) MemPrefs() prefs.Memory { return f.livePrefs().Memory() }

// FallbackProfile is the spawn default when [defaults] profile is unset:
// a Copilot-driven profile, whatever tool the admiral itself runs (ADR-144).
const FallbackProfile = "claude-copilot"

// DefaultProfile is what a spawn tool uses when the call names no profile:
// [defaults] profile, else FallbackProfile if it is defined ("" = neither).
func (f *Fleet) DefaultProfile() string {
	if p := f.livePrefs().DefaultProfile(); p != "" {
		return p
	}
	if _, ok := f.Profiles[FallbackProfile]; ok {
		return FallbackProfile
	}
	return ""
}

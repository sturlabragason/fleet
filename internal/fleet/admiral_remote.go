package fleet

import (
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

// Remote Control link states an admiral border and fleet doctor show (ADR-309).
const (
	RemoteOn  = "on"
	RemoteOff = "off"
)

// AdmiralRemote is admiral name's Claude Code Remote Control link, RemoteOn
// or RemoteOff, read from Claude's own process file for its pane. It is ""
// when [admiral] remote_control does not name the admiral, its tool is not
// claude, it runs under the acp driver (no flag there), or it has no pane.
func (f *Fleet) AdmiralRemote(name string) string {
	if !f.Prefs.RemoteControl(name) {
		return ""
	}
	target := Session + ":main"
	pane, err := supervisor.FindPaneOf(f.T, target, name)
	if err != nil {
		return ""
	}
	s := supervisor.CurrentOf(f.Home, f.T, target, name)
	p, ok := f.Profiles[s.Profile]
	if !ok || p.Family() != tools.FamilyClaude || s.Driver == board.DriverACP {
		return ""
	}
	if on, _ := sessions.ClaudeRemote(p.ClaudeConfigDir(), Session, pane); on {
		return RemoteOn
	}
	return RemoteOff
}

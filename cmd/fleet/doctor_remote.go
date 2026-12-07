package main

import (
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

// checkRemote is the main admiral's Remote Control line (ADR-309), for a
// claude admiral only: a warn when [admiral] remote_control is off, since
// every new session then starts without the link, or when it is on but the
// running admiral has no link. ok is false for any other admiral tool, and
// under the acp driver, whose launch gets no flag.
func checkRemote(env doctorEnv, pr *prefs.Prefs, ps map[string]tools.Profile) (doctorCheck, bool) {
	prof, _, _ := resolveAdmiralProfile("", ps, env.getenv, supervisor.LoadChoiceOf(env.home, supervisor.Main), pr.AdmiralProfile())
	p, ok := ps[prof]
	if !ok || p.Family() != tools.FamilyClaude || pr.AdmiralDriver() == prefs.DriverACP && fleet.AdmiralACPCapable(p) {
		return doctorCheck{}, false
	}
	c := doctorCheck{Name: "remote control"}
	if !pr.RemoteControl(supervisor.Main) {
		c.Level, c.Detail = levelWarn, "off: the "+prof+" admiral starts each new session without Remote Control"
		c.Fix = "set remote_control = true under [admiral] in config.toml, then fleet admiral reset"
		return c, true
	}
	state := ""
	if env.remote != nil {
		state = env.remote()
	}
	if state == fleet.RemoteOff {
		c.Level, c.Detail = levelWarn, "on in config.toml, but the running admiral has no link"
		c.Fix = "fleet admiral reset, or type /remote-control in its pane"
		return c, true
	}
	c.Level, c.Detail = levelOK, "on: the "+prof+" admiral starts with --remote-control"
	if state == fleet.RemoteOn {
		c.Detail += ", link up"
	}
	return c, true
}

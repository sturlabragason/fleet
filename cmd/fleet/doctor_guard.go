package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/browser"
	"github.com/sturlabragason/fleet/internal/rmguard"
	"github.com/sturlabragason/fleet/internal/tools"
)

// checkGuard says, per profile, whether the tool's pre-command hook runs the
// bash guard, and whether fleet's rm shim, the backstop every profile gets,
// is installed (ADR-334). It only reads files.
func checkGuard(home, userHome string, profiles map[string]tools.Profile) (doctorCheck, bool) {
	if userHome == "" || len(profiles) == 0 {
		return doctorCheck{}, false
	}
	var off []string
	for name, p := range profiles {
		if p.Family() != tools.FamilyFake && !guardWired(p, userHome) {
			off = append(off, name)
		}
	}
	slices.Sort(off)
	shim := filepath.Join(browser.Dir(home), rmguard.Shim)
	_, err := os.Stat(shim)
	c := doctorCheck{Name: "delete guard", Level: levelOK, Detail: "bash-guard hook on every profile; rm shim installed"}
	if len(off) > 0 {
		c.Level = levelInfo
		c.Detail = "no bash-guard hook on " + strings.Join(off, ", ") + "; fleet's rm shim is their only delete guard"
		c.Fix = "wire contrib/hooks/bash-guard.sh into the tool's pre-command hook where the tool has one"
	}
	if err != nil {
		c.Level = levelWarn
		c.Detail = "rm shim missing at " + shim + " (written at the next spawn); " + c.Detail
		c.Fix = "spawn any agent: fleet spawn --fake g && fleet close g"
	}
	return c, true
}

// guardWired reports whether the profile's tool config runs bash-guard
// before a shell command. vibe and pi have no such hook.
func guardWired(p tools.Profile, userHome string) bool {
	dir := func(env, def string) string {
		if v := p.Env[env]; v != "" {
			return strings.NewReplacer("$HOME", userHome, "${HOME}", userHome, "~", userHome).Replace(v)
		}
		return filepath.Join(userHome, def)
	}
	switch p.Family() {
	case tools.FamilyClaude:
		return mentions(filepath.Join(dir("CLAUDE_CONFIG_DIR", ".claude"), "settings*.json"), "bash-guard")
	case tools.FamilyCopilot:
		d := dir("COPILOT_HOME", ".copilot")
		return mentions(filepath.Join(d, "hooks", "*.json"), "bash-guard") || mentions(filepath.Join(d, "config.json"), "bash-guard")
	case tools.FamilyAgy:
		return mentions(filepath.Join(userHome, ".gemini", "settings.json"), "bash-guard")
	}
	return false
}

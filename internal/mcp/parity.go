package mcp

import "strings"

// CLIParity maps every `fleet` command (and `fleet admiral` subcommand) to
// the admiral MCP tool that does the same, or to why there is none (ADR-86):
// "user: …" for the user's own terminal or keys, "agent: …" for what an
// agent runs in its own worktree, "infra: …" for what fleet itself runs,
// and "integration: fleet_<name> …" for a command of an integration whose
// admiral verbs are grouped under that one tool's `action` argument (ADR-126).
// A test fails when a command in the usage text has no entry here, or a tool
// named here is missing, so a new command can't skip the admiral.
var CLIParity = map[string]string{
	"up":              "user: starts the tmux session the admiral runs in",
	"ui":              "user: the overview TUI in a terminal",
	"spawn":           "fleet_spawn",
	"adopt":           "fleet_adopt",
	"sessions":        "fleet_sessions",
	"ls":              "fleet_status",
	"info":            "fleet_info",
	"spend":           "fleet_status",
	"burn":            "infra: quota-burn tick driven by a systemd user timer (ADR-190); the user reviews branches from --review",
	"harness":         "infra: agent CLI updates driven by a systemd user timer (ADR-236); changes and failures reach the admiral as notes and open items",
	"schedule":        "user: installs systemd user timers on the user's machine (ADR-211); a timer runs `fleet schedule run`, and missed runs reach the admiral as open items",
	"estimate":        "user: tunes the estimator and shows its calibration (ADR-208); fleet shows the admiral only the agents' own progress ETAs (ADR-243)",
	"stats":           "user: counts fleet's own interventions for tuning its policy (ADR-154); the admiral needs no tool",
	"retro":           "user: playbook trials are started and promoted by a human only, so no agent tool (ADR-204)",
	"send":            "fleet_send",
	"peek":            "fleet_peek",
	"close":           "fleet_close",
	"park":            "fleet_park",
	"wake":            "fleet_park",
	"takeover":        "fleet_takeover",
	"team":            "fleet_team",
	"mcp":             "infra: the MCP server itself",
	"connect":         "fleet_admiral_add",
	"mail":            "agent: agent-to-agent mail (peer tools); the admiral reads it with fleet_access limit=N",
	"access":          "fleet_access_decide",
	"report":          "agent: an agent's report (peer tool fleet_report)",
	"trix":            "fleet_query",
	"reports":         "fleet_reports",
	"wait":            "fleet_wait",
	"admiral":         "fleet_admirals",
	"admiral add":     "fleet_admiral_add",
	"admiral ls":      "fleet_admirals",
	"admiral close":   "fleet_admiral_close",
	"admiral min":     "user: pane layout",
	"admiral act":     "user: the admiral pane key bindings",
	"admiral reply":   "user: quotes into the admiral's own input box (Alt-r)",
	"admiral give":    "fleet_handover",
	"admiral reset":   "fleet_handoff",
	"admiral profile": "fleet_admiral_profile",
	"admiral restart": "fleet_admiral_profile",
	"note":            "fleet_note",
	"rule":            "fleet_note",
	"playbook":        "agent: prints the playbook fleet already prepends to every spawn prompt",
	"touching":        "fleet_touching",
	"exec":            "agent: runs a build or test from its own worktree",
	"worktrees":       "fleet_worktrees",
	"branches":        "fleet_branches",
	"adr":             "fleet_adr",
	"run":             "fleet_spawn",
	"design":          "agent: prints one part of the repo's DESIGN.md for an agent working in it (ADR-195)",
	"page":            "agent: an agent writes a page brief and publishes it from its shell (ADR-197); the admiral runs the same command",
	"merge":           "agent: runs in the agent's own worktree (playbook checklist step 8); the admiral asks the agent",
	"graph":           "user: builds the repo's code graph; fleet hands it to agents through GRAPHIFY_OUT (ADR-128, ADR-141)",
	"profiles":        "fleet_profiles",
	"models":          "fleet_profiles",
	"snap":            "user: captures status fixtures for fleet's own tests",
	"wall":            "fleet_wall",
	"present":         "fleet_wall",
	"keys":            "user: the hotkeys",
	"changes":         "fleet_changes",
	"recall":          "fleet_recall",
	"day":             "fleet_recall",
	"version":         "fleet_changes",
	"config":          "user: explains the user's own config.toml layers",
	"doctor":          "user: a pre-flight check of the user's machine before fleet up",
	"logo":            "user: plays the start-up banner in the user's terminal",
	"update":          "user: the auto-upgrade state and a manual upgrade; the admiral is told of upgrades on its next tool result (ADR-114)",
	"watch":           "infra: the status watcher fleet up starts",
	"web":             "user: a browser view the user starts",
	"hook":            "infra: tool hooks call it",
	"kagent":          "infra: the kagent profile's ACP adapter, run by acp-host; spawn it with fleet_spawn profile=kagent (ADR-145)",
}

// integrationPrefix marks a CLIParity value whose command belongs to an
// integration's grouped admiral tool (ADR-126).
const integrationPrefix = "integration:"

// ParityTool is the admiral tool for a CLIParity value, "" for an exclusion.
func ParityTool(v string) string {
	if strings.HasPrefix(v, "fleet_") {
		return v
	}
	if t, ok := IntegrationTool(v); ok {
		return t
	}
	return ""
}

// IntegrationTool is the grouped tool an "integration: fleet_<name> …"
// value names; ok is false for any other value.
func IntegrationTool(v string) (string, bool) {
	rest, ok := strings.CutPrefix(v, integrationPrefix)
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	if !strings.HasPrefix(name, "fleet_") {
		return "", false
	}
	return name, true
}

// ToolNames lists the admiral server's tools.
func ToolNames() []string {
	out := make([]string, len(toolDefs))
	for i, t := range toolDefs {
		out[i] = t.Name
	}
	return out
}

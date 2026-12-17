package mcp

import "strings"

// CLIParity maps every `fleet` command (and `fleet admiral` subcommand) to
// the admiral MCP tool that does the same, or to why there is none (ADR-86):
// "user: …" for the user's own terminal or keys, "agent: …" for what an
// agent runs in its own worktree, "infra: …" for what fleet itself runs,
// and "integration: fleet_<name> …" for a command of an integration whose
// admiral verbs are grouped under that one tool's `action` argument (ADR-126).
// A test fails when a command in the usage text has no entry here, or a tool
// named here is missing, so a new command can't skip the admiral. A grouped
// tool (ADR-242) is named with its action: "fleet_repo action=worktrees".
var CLIParity = map[string]string{
	"up":              "fleet_wall action=up",
	"ui":              "user: the overview TUI in a terminal",
	"spawn":           "fleet_spawn",
	"adopt":           "fleet_adopt",
	"sessions":        "fleet_sessions",
	"ls":              "fleet_status",
	"queue":           "fleet_spawn",
	"info":            "fleet_info",
	"spend":           "fleet_status",
	"burn":            "infra: quota-burn tick driven by a systemd user timer (ADR-190); the user reviews branches from --review",
	"harness":         "infra: agent CLI updates driven by a systemd user timer (ADR-236); changes and failures reach the admiral as notes and open items",
	"autostart":       "user: installs the systemd user unit that starts fleet after a reboot on the user's machine (ADR-297); never run by an admiral",
	"schedule":        "user: installs systemd user timers on the user's machine (ADR-211); a timer runs `fleet schedule run`, and missed runs reach the admiral as open items",
	"rounds":          "infra: decision rounds, the Monday list, the trial and page expiry run from a systemd user timer (ADR-291); results reach the admiral as reports",
	"estimate":        "user: tunes the estimator and shows its calibration (ADR-208); fleet shows the admiral only the agents' own progress ETAs (ADR-243)",
	"stats":           "user: counts fleet's own interventions for tuning its policy (ADR-154); the admiral needs no tool",
	"perf":            "user: the admiral's and agents' performance report for the user and the weekly sprint review (ADR-279); the admiral needs no tool",
	"retro":           "user: playbook trials are started and promoted by a human only, so no agent tool (ADR-204)",
	"send":            "fleet_send",
	"deck":            "user: the decision deck the user answers questions in (ADR-245); the admiral answers an agent with fleet_send",
	"peek":            "fleet_peek",
	"close":           "fleet_close",
	"park":            "fleet_park",
	"wake":            "fleet_park",
	"takeover":        "fleet_takeover",
	"team":            "fleet_team",
	"mcp":             "infra: the MCP server itself",
	"connect":         "fleet_admiral action=add",
	"mail":            "agent: agent-to-agent mail (peer tools); the admiral reads it with fleet_mail action=access limit=N",
	"access":          "fleet_access_decide",
	"report":          "agent: an agent's report (peer tool fleet_report)",
	"trix":            "fleet_query",
	"clara":           "fleet_query select=cards (init and rules: user or agent shell, they write the repo)",
	"reports":         "fleet_reports",
	"wait":            "fleet_wait",
	"admiral":         "fleet_admiral action=list",
	"admiral add":     "fleet_admiral action=add",
	"admiral ls":      "fleet_admiral action=list",
	"admiral close":   "fleet_admiral action=close",
	"admiral min":     "user: pane layout",
	"admiral act":     "user: the admiral pane key bindings",
	"admiral reply":   "user: quotes into the admiral's own input box (Alt-r)",
	"admiral give":    "fleet_admiral action=give",
	"admiral reset":   "fleet_admiral action=handoff",
	"admiral profile": "fleet_admiral action=profile",
	"admiral restart": "fleet_admiral action=profile",
	"note":            "fleet_note",
	"prune":           "user: a one-off clean-up of the admiral's todo list and pins the user OKs (ADR-344); fleet_note done= and retire= do it item by item",
	"rule":            "fleet_note",
	"playbook":        "agent: prints the playbook fleet already prepends to every spawn prompt",
	"touching":        "fleet_repo action=touching",
	"lease":           "agent: declares the files it is about to edit from its own worktree, and its pre-commit hook runs `fleet lease check` (ADR-348); the admiral sees leases in fleet touching",
	"exec":            "agent: runs a build or test from its own worktree",
	"worktrees":       "fleet_repo action=worktrees",
	"branches":        "fleet_repo action=branches",
	"checkpoints":     "fleet_repo action=checkpoints",
	"rollback":        "fleet_repo action=rollback",
	"adr":             "fleet_repo action=adr_list",
	"run":             "fleet_spawn",
	"design":          "agent: prints one part of the repo's DESIGN.md for an agent working in it (ADR-195)",
	"page":            "agent: an agent writes a page brief and publishes it from its shell (ADR-197); the admiral runs the same command",
	"merge":           "agent: runs in the agent's own worktree (playbook checklist step 8); the admiral asks the agent",
	"graph":           "user: builds the repo's code graph; fleet hands it to agents through GRAPHIFY_OUT (ADR-128, ADR-141); agent: `fleet graph find|show` reads its floorplan in the agent's own worktree (ADR-282)",
	"profiles":        "fleet_profiles",
	"models":          "fleet_profiles",
	"snap":            "user: captures status fixtures for fleet's own tests",
	"wall":            "fleet_wall",
	"present":         "fleet_wall",
	"sidepane":        "fleet_wall",
	"keys":            "user: the hotkeys",
	"changes":         "fleet_help topic=changes",
	"recall":          "fleet_recall",
	"day":             "fleet_recall",
	"away":            "user: the catch-up a pane focus shows the user; the admiral reads fleet_reports and fleet_brief",
	"capture":         "user: the user's desktop hotkey to the admiral (ADR-250); it arrives as a report from capture",
	"pomodoro":        "fleet_wall action=pomodoro",
	"timer":           "fleet_wall action=timer",
	"burst":           "user: the user's own focus timer (ADR-248); the watcher runs it from his activity and reports its summary from burst (ADR-271)",
	"tips":            "user: feature tips for the user (ADR-259); the admiral gets the one on show at the end of a wake or fleet_brief",
	"version":         "fleet_help topic=changes",
	"config":          "user: explains the user's own config.toml layers",
	"doctor":          "user: a pre-flight check of the user's machine before fleet up",
	"logo":            "user: plays the start-up banner in the user's terminal",
	"theme":           "fleet_admiral action=theme",
	"update":          "user: the auto-upgrade state and a manual upgrade; the admiral is told of upgrades on its next tool result (ADR-114)",
	"watch":           "infra: the status watcher fleet up starts",
	"web":             "user: a browser view the user starts",
	"canvas":          "agent: an agent publishes a visual from its shell (ADR-332); the admiral opens the canvas with fleet_wall action=canvas",
	"hook":            "infra: tool hooks call it",
	"keyring-wait":    "infra: fleet puts it in front of a copilot pane so the tool starts once the keyring is unlocked (ADR-347)",
	"kagent":          "infra: the kagent profile's ACP adapter, run by acp-host; spawn it with fleet_spawn profile=kagent (ADR-145)",
}

// integrationPrefix marks a CLIParity value whose command belongs to an
// integration's grouped admiral tool (ADR-126).
const integrationPrefix = "integration:"

// ParityTool is the admiral tool for a CLIParity value, "" for an exclusion.
func ParityTool(v string) string {
	if strings.HasPrefix(v, "fleet_") {
		name, _, _ := strings.Cut(v, " ") // "fleet_repo action=adr_claim"
		return name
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

// ToolNames lists the admiral server's tools as tools/list has them, grouped
// (ADR-242).
func ToolNames() []string {
	var out []string
	for _, t := range collapse(toolDefs, func(t tool) tool { return t }) {
		out = append(out, t.Name)
	}
	return out
}

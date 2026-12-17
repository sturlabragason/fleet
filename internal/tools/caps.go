package tools

import (
	"path/filepath"
	"slices"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Capabilities: what a profile's tool can do, which fleet asks instead of
// comparing tool names (ADR-254). Keyed ones follow the profile keys that
// carry them; the rest come from the profile's `capabilities` list.
const (
	CapACP         = "acp"          // keyed: acp or acp_command
	CapResume      = "resume"       // keyed: resume
	CapPlanMode    = "plan-mode"    // keyed: a "plan" starting mode
	CapModelSelect = "model-select" // keyed: model_args
	CapMCP         = "mcp"          // keyed: peer_args, plugin_mcp or acp_mcp = "session"
	CapSubagents   = "subagents"    // the tool runs subagents of its own
	// CapAdmiralMCP: the admiral gets the fleet MCP tools under this tool.
	CapAdmiralMCP = "admiral-mcp"
	// CapAdmiralACP: an admiral can run on it under `fleet acp-host`
	// (ADR-227), when the tool serves ACP itself.
	CapAdmiralACP = "admiral-acp"
	// CapSessionEvents: under acp the tool sends its own session events
	// once asked to, which tell a foreground turn from a subagent's.
	CapSessionEvents = "session-events"
	// CapContextFill: fleet reads the agent's context fill from its
	// session files (supervisor.Fill).
	CapContextFill = "context-fill"
	// CapKeyring: the tool reads its sign-in from the desktop secret
	// service, so fleet starts it only once that is unlocked (ADR-347).
	// It follows the copilot command, not the family: a profile with
	// copilot's patterns may run something else.
	CapKeyring = "keyring"
)

// keyedCaps are the capabilities read from profile keys, never from the list.
var keyedCaps = map[string]func(Profile) bool{
	CapACP:         func(p Profile) bool { return len(p.ACP) > 0 || len(p.ACPCommand) > 0 },
	CapResume:      func(p Profile) bool { return len(p.Resume) > 0 },
	CapPlanMode:    func(p Profile) bool { return p.HasMode("plan") },
	CapModelSelect: func(p Profile) bool { return len(p.ModelArgs) > 0 },
	CapMCP:         func(p Profile) bool { return len(p.PeerArgs) > 0 || p.PluginMCP || p.ACPSessionMCP() },
}

// familyCaps are the listed capabilities a profile with no capabilities
// key gets from its family: the built-in profiles' defaults.
var familyCaps = map[string][]string{
	FamilyCopilot: {CapSubagents, CapAdmiralMCP, CapAdmiralACP, CapSessionEvents, CapContextFill},
	FamilyClaude:  {CapSubagents, CapAdmiralMCP},
}

// listedCaps are the capabilities a `capabilities` list can grant.
var listedCaps = []string{CapSubagents, CapAdmiralMCP, CapAdmiralACP, CapSessionEvents, CapContextFill, CapKeyring}

// Can reports whether the profile has capability c.
func (p Profile) Can(c string) bool {
	if f, ok := keyedCaps[c]; ok {
		return f(p)
	}
	// The Copilot CLI sends its session events under any profile that runs
	// it: such a profile takes copilot's acp keys by its command (ADR-74 (i)).
	// The same goes for its sign-in in the keyring.
	if (c == CapSessionEvents || c == CapKeyring) && filepath.Base(p.Command) == "copilot" {
		return true
	}
	if p.Capabilities == nil {
		return slices.Contains(familyCaps[p.Family()], c)
	}
	return slices.Contains(p.Capabilities, c)
}

// Caps lists the profile's capabilities, sorted.
func (p Profile) Caps() []string {
	var out []string
	for c := range keyedCaps {
		if p.Can(c) {
			out = append(out, c)
		}
	}
	for _, c := range listedCaps {
		if p.Can(c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// checkCaps warns on a listed capability that is unknown or that the
// profile's keys carry instead; Can ignores it.
func checkCaps(ps map[string]Profile) {
	for name, p := range ps {
		for _, c := range p.Capabilities {
			if !slices.Contains(listedCaps, c) {
				logx.For("tools").Warn("capability ignored: unknown, or set by the profile's keys", "profile", name, "capability", c)
			}
		}
	}
}

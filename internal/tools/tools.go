// Package tools holds data-driven tool profiles (built-in defaults merged with
// ~/.fleet/tools.toml) and builds the spawn/resume command lines.
package tools

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// Profile describes how to launch one tool variant.
type Profile struct {
	Name     string
	Command  string
	Args     []string
	Env      map[string]string
	LaunchID []string // args to set a session id at launch, with {id}; empty = not supported
	Resume   []string // args to resume, with {id}
	Patterns string   // status pattern set name
	// FamilyKey is the `family` key: which tool-private code the profile
	// gets (ADR-126). Empty = the patterns value; read it through Family().
	FamilyKey string
	// SessionPath is a glob (with {id} and a leading ~) where the tool stores a
	// session; used by adopt to check it exists. Empty = no check.
	SessionPath string
	// SubagentLog is the tool's session event log (with {id} and a leading ~),
	// read for subagent dots (DESIGN.md §4 Subagents). Empty = no dots.
	SubagentLog string

	// PromptArgs carry the initial prompt at launch, with {prompt} substituted.
	// When set and a prompt is given, fleet does not paste afterwards.
	PromptArgs []string
	// ModeArgs maps a starting-mode name to the args that select it.
	ModeArgs map[string][]string
	// DefaultMode is the starting mode when neither the spawn nor
	// config.toml names one ("" = the tool's own default).
	DefaultMode string
	// ContextArgs maps a context level to the args that size the tool's
	// own context: built-in tools and servers the agent at that level does
	// not need (ADR-60). Keys are the effort levels (light, standard, pro)
	// plus "leader", which a squad leader uses at any effort when set.
	ContextArgs map[string][]string
	// WorkerEnv is added to Env for an agent that neither leads a squad
	// nor talks to the user directly, at spawn and wake. {} opts out.
	WorkerEnv map[string]string
	// ReadOnlyArgs make the tool itself refuse shell commands and file
	// writes, whatever its mode (ADR-209): a read-only agent gets them
	// after its context args. Empty = the profile can't run one, and a
	// read-only spawn of it is refused.
	ReadOnlyArgs []string
	// ModeKeys maps a starting-mode name to tmux key names sent once the pane
	// is ready, for tools that only offer a keystroke.
	ModeKeys map[string][]string
	// Ready is a regex that means "the TUI is accepting input". Empty = fall
	// back to the profile's status patterns.
	Ready string
	// PeerArgs wire the agent-scoped fleet MCP server (DESIGN §6.6), with
	// {peer_mcp} / {peer_mcp_claude}. Inserted straight after the command.
	PeerArgs []string
	// HookArgs wire the tool's own status hooks to `fleet hook`, with
	// {hooks} (ADR-49). They are per-agent settings passed on the command
	// line, so the user's own settings file is never written to. Left out
	// when the vars carry no hook config.
	HookArgs []string
	// PluginArgs load the agent's fleet plugin dir (ADR-99), with
	// {plugin}: its hooks call `fleet hook`. Left out when the vars carry
	// no plugin. Under the acp driver a tool's own server takes them; an
	// adapter takes the plugin through ACPMeta instead.
	PluginArgs []string
	// PluginMCP puts the peer MCP server in the plugin's .mcp.json, and
	// drops PeerArgs while the plugin is loaded (ADR-99).
	PluginMCP bool
	// NativeBinary starts the Copilot CLI's native binary instead of the
	// Node launcher on PATH (see NativeBinary). It skips the launcher's
	// version pick and auto-update. Default off.
	NativeBinary bool
	// UserMCPConfig is the file where the tool keeps the user's global MCP
	// servers ({"mcpServers":{name:...}}), ~ expanded. Empty = none.
	UserMCPConfig string
	// UserMCPOff are the args that switch those servers off for a worker
	// (ADR-91). An arg list holding {server} is repeated once per server;
	// one without it is added once. Either way only when there is a server
	// to switch off. Added after the peer args on both drivers.
	UserMCPOff []string
	// ACP are the args after the profile's own args that start the tool's
	// ACP server on stdio (DESIGN §7d, ADR-74). Empty = the profile can't
	// run under the acp driver.
	ACP []string
	// ACPModeArgs maps a starting-mode name to its args under the acp
	// driver, where keystroke modes don't exist.
	ACPModeArgs map[string][]string
	// Driver is the profile's default driver, "tmux" or "acp", used when
	// neither the spawn nor config.toml picks one (DESIGN §7d, ADR-74).
	// Empty = tmux.
	Driver string

	// ACPCommand is a separate ACP server (an adapter) that replaces
	// command, args, peer_args, context args and extra args under the acp
	// driver (ADR-76). Empty = the tool itself serves ACP.
	ACPCommand []string
	// ACPModes maps a starting-mode name to the ACP session mode the host
	// sets with session/set_mode; "default" is used when no mode is set.
	ACPModes map[string]string
	// ACPEnvVars is extra env under the acp driver, over Env. The value
	// {command_path} is the profile's command looked up on PATH.
	ACPEnvVars map[string]string
	// ACPMCP is "session" when the peer MCP server goes in the session's
	// mcpServers instead of peer_args.
	ACPMCP string
	// ACPUnsetEnv are inherited variables the host drops before it starts
	// the ACP server (ADR-76: never an API key or token for a subscription).
	ACPUnsetEnv []string
	// ACPFrom names a profile whose acp keys this one takes where it sets
	// none itself.
	ACPFrom string
	// ACPMeta is "claude" when the adapter takes the plugin dir and the
	// settings in session/new _meta.claudeCode.options (ADR-99).
	ACPMeta string
	// ACPSteer is how the tool takes a message mid-turn when it does not
	// advertise ACP steering: "prompt" (a second session/prompt joins the
	// turn) or "cancel", the default (fleet cancels the turn and resends).
	ACPSteer string

	// ModelArgs select a model on the tool's command line, with {model}
	// ("--model", "{model}"). Empty = the tool has no model flag and fleet
	// never picks one for it (ADR-100).
	ModelArgs []string
	// DefaultModel is the model fleet pins with model_args when neither
	// args nor extra_args name one, so the agent never runs the tool's own
	// default (ADR-100). Empty = leave the tool's default.
	DefaultModel string
	// ModelFamily, when set ("claude-opus"), makes the default the newest
	// model in that family the tool lists over ACP, by version number;
	// default_model is the fallback (ADR-157). Empty = default_model as is.
	ModelFamily string
	// ModelAliases maps a model name the tool's CLI takes to the id its
	// ACP session offers (copilot: fusion = auto), so the board, the argv
	// and the session's set_model all use one id (ADR-318).
	ModelAliases map[string]string
	// ModelDropArgs maps a model to flags it refuses (copilot's auto:
	// --reasoning-effort); WithModel drops each, with its value, from args
	// and context_args (ADR-318).
	ModelDropArgs map[string][]string
	// ACPModelEnv is the variable an acp_command adapter reads its model
	// from (ANTHROPIC_MODEL); WithModel sets it.
	ACPModelEnv string

	// PromptNote is appended after the worker playbook for this profile's
	// agents: the tool's own quirks, kept out of the shared text (ADR-156).
	PromptNote string
	// Brief is "lean" for a tool whose agents should get the short built-in
	// brief (playbook.Lean) instead of the effort-level playbook and the
	// user's worker.md: a pay-per-token tool resends its whole history on
	// every call (ADR-352). "" is the normal playbook.
	Brief string
	// EffortPrefix starts a message that runs one turn at higher effort
	// ("ultrathink" for Claude Code); fleet_info shows it (ADR-156).
	EffortPrefix string

	// Capabilities lists what the tool can do beyond what its keys show
	// (subagents, admiral-mcp, ...; caps.go, ADR-254). Unset = its
	// family's defaults. Read it through Can.
	Capabilities []string

	// Install says how to get the profile's command when it is not on
	// PATH; fleet doctor shows it, and fleet never installs it (ADR-255).
	Install string

	// ReportedTokens lists the token types the tool reports (input,
	// output, cache_read, cache_write); fleet spend shows the others as
	// not reported instead of 0 (ADR-326). nil = the key is absent, and
	// every type counts as reported.
	ReportedTokens []string
}

// TokenTypes are the token types a session file can carry, as spend's JSON
// names them without the _tokens suffix.
var TokenTypes = []string{"input", "output", "cache_read", "cache_write"}

// NotReported is the token types the profile's reported_tokens leaves out,
// in TokenTypes order; nil when the key is absent (ADR-326).
func (p Profile) NotReported() []string {
	if p.ReportedTokens == nil {
		return nil
	}
	var out []string
	for _, t := range TokenTypes {
		if !slices.Contains(p.ReportedTokens, t) {
			out = append(out, t)
		}
	}
	return out
}

// HasACP reports whether the profile can run under the acp driver.
func (p Profile) HasACP() bool { return p.Can(CapACP) }

// ACPLabel names the profile's ACP server for people: the adapter package
// ("claude-agent-acp@0.103.0") or the tool and its acp args ("copilot
// --acp"). "" when the profile has no ACP server.
func (p Profile) ACPLabel() string {
	if n := len(p.ACPCommand); n > 0 {
		s := p.ACPCommand[n-1]
		return s[strings.LastIndex(s, "/")+1:]
	}
	if len(p.ACP) == 0 {
		return ""
	}
	return strings.Join(append([]string{filepath.Base(p.Command)}, p.ACP...), " ")
}

// ACPOptIn reports whether the acp driver must be chosen for this profile
// by name (--driver, its own config section or its tool profile): an
// adapter profile is never moved to acp by [defaults] (ADR-76).
func (p Profile) ACPOptIn() bool { return len(p.ACPCommand) > 0 }

// ACPSessionMCP reports whether the peer MCP server goes over the session.
func (p Profile) ACPSessionMCP() bool { return p.ACPMCP == "session" }

// ACPSessionMode is the session mode to set for a starting mode ("" = none).
func (p Profile) ACPSessionMode(mode string) string {
	if mode == "" {
		mode = "default"
	}
	return p.ACPModes[mode]
}

// acpTools are the tools that serve ACP themselves and run under the acp
// driver by default (ADR-74 (h), (i)): any profile whose command is one of
// them gets it, whatever the profile is called.
var acpTools = map[string]bool{"copilot": true, "agy": true}

// acpTool is the built-in profile named for p's tool when that tool serves
// ACP itself, else "".
func (p Profile) acpTool() string {
	if b := filepath.Base(p.Command); acpTools[b] {
		return b
	}
	return ""
}

// DefaultDriver is the profile's own default driver, below config.toml and
// the spawn flag: its driver key, else acp when it runs copilot or agy and
// can run under acp (ADR-74 (i)), else "" (tmux). An adapter profile is
// never acp by default (ADR-76).
func (p Profile) DefaultDriver() string {
	if p.Driver != "" {
		return p.Driver
	}
	if p.acpTool() != "" && p.HasACP() && !p.ACPOptIn() {
		return "acp"
	}
	return ""
}

// CommandPathVar in acp_env is the profile's command resolved on PATH.
const CommandPathVar = "{command_path}"

// ACPNeedsCommandPath reports whether acp_env uses {command_path}.
func (p Profile) ACPNeedsCommandPath() bool {
	for _, v := range p.ACPEnvVars {
		if strings.Contains(v, CommandPathVar) {
			return true
		}
	}
	return false
}

// ACPEnv is the env under the acp driver: Env, then acp_env with
// {command_path} replaced by commandPath.
func (p Profile) ACPEnv(commandPath string) map[string]string {
	out := make(map[string]string, len(p.Env)+len(p.ACPEnvVars))
	maps.Copy(out, p.Env)
	// An npm shim on Windows (claude.cmd) can't be spawned by the adapter
	// without a shell: leave the variable unset, and the adapter runs the
	// Claude Code it bundles.
	shim := strings.HasSuffix(strings.ToLower(commandPath), ".cmd") || strings.HasSuffix(strings.ToLower(commandPath), ".bat")
	for k, v := range p.ACPEnvVars {
		if shim && strings.Contains(v, CommandPathVar) {
			continue
		}
		out[k] = strings.ReplaceAll(v, CommandPathVar, commandPath)
	}
	return out
}

// HasMode reports whether the profile knows the named starting mode.
func (p Profile) HasMode(mode string) bool {
	if mode == "" {
		return true
	}
	_, a := p.ModeArgs[mode]
	_, k := p.ModeKeys[mode]
	return a || k
}

// BriefLean is the brief key's value for the short built-in brief (ADR-352).
const BriefLean = "lean"

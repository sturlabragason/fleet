// Package tools holds data-driven tool profiles (built-in defaults merged with
// ~/.fleet/tools.toml) and builds the spawn/resume command lines.
package tools

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/logx"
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
	// ContextArgs maps a context level to the args that size the tool's
	// own context: built-in tools and servers the agent at that level does
	// not need (ADR-60). Keys are the effort levels (light, standard, pro)
	// plus "leader", which a squad leader uses at any effort when set.
	ContextArgs map[string][]string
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
	// ACPModelEnv is the variable an acp_command adapter reads its model
	// from (ANTHROPIC_MODEL); WithModel sets it.
	ACPModelEnv string

	// PromptNote is appended after the worker playbook for this profile's
	// agents: the tool's own quirks, kept out of the shared text (ADR-156).
	PromptNote string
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

// AutoMode is the canonical starting mode that means "run every tool call
// without asking". Each tool spells it differently (`--allow-all --autopilot`,
// `--permission-mode bypassPermissions`, `--dangerously-skip-permissions`,
// `--auto-approve`), so every built-in profile maps this one name to its own
// flag and `mode = "auto"` in the local preferences covers the whole fleet
// (ADR-56).
const AutoMode = "auto"

// HasMode reports whether the profile knows the named starting mode.
func (p Profile) HasMode(mode string) bool {
	if mode == "" {
		return true
	}
	_, a := p.ModeArgs[mode]
	_, k := p.ModeKeys[mode]
	return a || k
}

// ClaudeACPVersion pins the Claude ACP adapter (ADR-76). It releases daily,
// with breaking changes, so bump it on purpose: see DESIGN.md ADR-76 for the
// steps and TestClaudeACPLive for the check.
const ClaudeACPVersion = "0.113.0"

// Models for the built-in Claude profiles (ADR-63). The claude CLI takes the
// alias "opus", which always resolves to the newest model, so it never
// drifts; its subagents inherit it (ADR-100). The Copilot CLI needs an exact id, so CopilotClaudeModel
// is the one place to bump it; a test fails if a built-in or example profile
// pins anything else.
const (
	CopilotClaudeModel = "claude-opus-5.5"
	ClaudeModel        = "opus"
)

// copilotModels and claudeModels are the model keys of the built-in
// profiles of each tool. Their default is Opus (ADR-100), so a Copilot
// profile that names no model is pinned to CopilotClaudeModel; a spawn may
// name any other model the tool offers (ADR-112).
const copilotModels = `model_args = ["--model", "{model}"]
default_model = "` + CopilotClaudeModel + `"`

const claudeModels = `model_args = ["--model", "{model}"]
default_model = "` + ClaudeModel + `"
acp_model_env = "ANTHROPIC_MODEL"`

// copilotLean are the Copilot CLI built-in tools no fleet agent uses, plus
// its built-in GitHub MCP server (ADR-60). Their schemas are sent on every
// model call, so a fresh agent starts about 20k tokens lighter without them.
// Nothing here is used by fleet's MCP or a worker playbook.
const copilotLean = "--excluded-tools run_dynamic_workflow dynamic_workflows_manage sql session_store_sql " +
	"store_memory vote_memory list_canvas_capabilities open_canvas invoke_canvas_action manage_schedule " +
	"read_resource semantic_code_search"

// copilotNoAgents also drops the subagent tools: only pro and a leader
// review with a subagent or delegate.
const copilotNoAgents = " task read_agent list_agents write_agent"

// copilotSkills lists skills by embedding lookup instead of all of them in
// every prompt (ADR-195). Copilot keeps the choice in its own config.
const copilotSkills = " --dynamic-retrieval skills=on"

// copilotContext is the context_args table shared by the Copilot profiles.
// --disable-builtin-mcps comes after --excluded-tools, which takes every
// argument up to the next flag. A light errand also thinks less (ADR-195).
const copilotContext = `context_args = { light = "` + copilotLean + copilotNoAgents + ` --disable-builtin-mcps --reasoning-effort low` + copilotSkills + `", ` +
	`standard = "` + copilotLean + copilotNoAgents + ` --disable-builtin-mcps` + copilotSkills + `", ` +
	`pro = "` + copilotLean + ` --disable-builtin-mcps` + copilotSkills + `", ` +
	`leader = "` + copilotLean + ` --disable-builtin-mcps` + copilotSkills + `" }`

// claudeContext caps Claude's 1M window at 250k before it compacts, so a
// long session stops re-reading half a million tokens a call, and runs a
// light errand at low effort (ADR-195).
const claudeContext = `context_args = { light = "--effort low --autocompact 250000", standard = "--autocompact 250000", pro = "--autocompact 250000", leader = "--autocompact 250000" }`

// copilotNote is the copilot family's prompt_note (ADR-156).
const copilotNote = "Copilot: if your MCP tools are deferred, load the fleet tools in your first response with one `tool_search_tool` call, pattern `^fleet-peer-fleet_`, never later. " +
	"In autopilot, end every done, blocked or question report with `fleet_report` and `task_complete` in the same response (it only ends the turn; a reply resumes you), never one after the other."

// Defaults are the built-in profiles. {fleet} is the fleet executable, {name}
// the agent name, {peer_mcp}/{peer_mcp_claude} the agent's peer MCP config,
// {hooks} its status-hook settings and {plugin} its fleet plugin dir.
//
// Every profile defines the AutoMode ("auto") mode; see its documentation.
const Defaults = `
[copilot]
command = "copilot"
prompt_args = ["-i", "{prompt}"]
mode_args = { auto = "--allow-all --autopilot", autopilot = "--allow-all --autopilot", plan = "--plan", interactive = "--mode interactive" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.copilot/session-state/{id}"
subagent_log = "~/.copilot/session-state/{id}/events.jsonl"
patterns = "copilot"
family = "copilot"
peer_args = ["--additional-mcp-config", "{peer_mcp}"]
plugin_args = ["--plugin-dir", "{plugin}"]
plugin_mcp = true
user_mcp_config = "~/.copilot/mcp-config.json"
user_mcp_off = ["--disable-mcp-server", "{server}"]
acp = ["--acp"]
acp_mode_args = { auto = "--allow-all", autopilot = "--allow-all" }
acp_modes = { auto = "#autopilot", autopilot = "#autopilot", interactive = "#agent" }  # mode config option values by suffix (ADR-228)
driver = "acp"
prompt_note = "` + copilotNote + `"
readonly_args = ["--deny-tool=shell", "--deny-tool=write"]
` + copilotContext + `
` + copilotModels + `

[claude-copilot]
command = "copilot"
args = ["--model", "` + CopilotClaudeModel + `", "--allow-all"]
prompt_args = ["-i", "{prompt}"]
mode_args = { auto = "--allow-all --autopilot", autopilot = "--allow-all --autopilot", plan = "--plan", interactive = "--mode interactive" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.copilot/session-state/{id}"
subagent_log = "~/.copilot/session-state/{id}/events.jsonl"
patterns = "copilot"
family = "copilot"
peer_args = ["--additional-mcp-config", "{peer_mcp}"]
plugin_args = ["--plugin-dir", "{plugin}"]
plugin_mcp = true
user_mcp_config = "~/.copilot/mcp-config.json"
user_mcp_off = ["--disable-mcp-server", "{server}"]
acp = ["--acp"]
acp_mode_args = { auto = "--allow-all", autopilot = "--allow-all" }
acp_modes = { auto = "#autopilot", autopilot = "#autopilot", interactive = "#agent" }  # mode config option values by suffix (ADR-228)
prompt_note = "` + copilotNote + `"
readonly_args = ["--deny-tool=shell", "--deny-tool=write"]
` + copilotContext + `
` + copilotModels + `

[claude]
command = "claude"
args = ["--model", "` + ClaudeModel + `", "--exclude-dynamic-system-prompt-sections"]
prompt_args = ["{prompt}"]
mode_args = { auto = "--permission-mode bypassPermissions", accept-edits = "--permission-mode acceptEdits", plan = "--permission-mode plan", bypass = "--permission-mode bypassPermissions" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.claude/projects/*/{id}.jsonl"
peer_args = ["--mcp-config", "{peer_mcp_claude}"]
user_mcp_config = "~/.claude.json"
user_mcp_off = ["--disallowedTools=mcp__{server}"]
hook_args = ["--settings", "{hooks}"]
plugin_args = ["--plugin-dir", "{plugin}"]
patterns = "claude"
family = "claude"
effort_prefix = "ultrathink"
acp_command = ["npx", "-y", "@agentclientprotocol/claude-agent-acp@` + ClaudeACPVersion + `"]
acp_modes = { default = "default", auto = "bypassPermissions", bypass = "bypassPermissions", accept-edits = "acceptEdits", plan = "plan" }
acp_env = { CLAUDE_CODE_EXECUTABLE = "{command_path}", ANTHROPIC_MODEL = "` + ClaudeModel + `" }
acp_mcp = "session"
acp_meta = "claude"
acp_unset_env = ["ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"]
readonly_args = ["--disallowedTools=Bash,Edit,Write,NotebookEdit"]
` + claudeContext + `
` + claudeModels + `

[agy]
command = "agy"
mode_args = { auto = "--dangerously-skip-permissions", accept-edits = "--mode accept-edits", plan = "--mode plan" }
resume = ["--conversation", "{id}"]
patterns = "agy"
family = "agy"
model_args = ["--model", "{model}"]
acp = ["acp"]
acp_mode_args = { auto = "--dangerously-skip-permissions" }
acp_steer = "prompt"  # a prompt mid-turn joins the running turn (agy 1.5.9, ADR-158)
driver = "acp"

[vibe]
command = "vibe"
mode_args = { auto = "--auto-approve", smart-approve = "--smart-approve", ask = "--agent ask" }
resume = ["--resume", "{id}"]
patterns = "vibe"
family = "vibe"
acp_command = ["vibe-acp"]
acp_modes = { auto = "auto-approve", accept-edits = "accept-edits", ask = "ask" }
acp_mcp = "session"

[pi]
command = "pi"
prompt_args = ["--", "{prompt}"]
mode_args = { auto = "" }
launch_id = ["--session-id", "{id}"]
resume = ["--session", "{id}"]
session_path = "~/.pi/agent/sessions/*/*_{id}.jsonl"
patterns = "pi"
family = "pi"
plugin_args = ["-e", "{plugin}/fleet-state.ts"]
plugin_mcp = true
model_args = ["--model", "{model}"]

[kagent]
command = "{fleet}"
family = "kagent"
acp_command = ["{fleet}", "kagent", "acp"]
mode_args = { auto = "" }
acp_mode_args = { auto = "" }
driver = "acp"

[fake]
command = "{fleet}"
args = ["fakeagent", "{name}"]
mode_args = { auto = "" }
patterns = "fake"
family = "fake"
ready = "fakeagent .+ ready"
acp = ["--acp"]
acp_steer = "prompt"  # the fake steers on a second prompt, like agy
acp_mode_args = { auto = "" }
`

// Path is the user override file.
func Path(home string) string { return filepath.Join(home, "tools.toml") }

// Load returns built-in profiles overridden field-by-field by the user file.
func Load(home string) (map[string]Profile, error) { return LoadWith(home, nil) }

// LoadWith is Load plus a third override layer (the [profile.<name>] sections
// of the local preferences file, already re-keyed to profile names). A
// tools.toml that does not parse is skipped, not fatal: the profiles come
// back without it, together with the error naming the file and line, so a
// broken file can't stop every fleet command (and every agent hook).
func LoadWith(home string, local conf.Doc) (map[string]Profile, error) {
	def, err := conf.Parse(Defaults)
	if err != nil {
		return nil, err
	}
	user, userErr := conf.ParseFile(Path(home))
	if userErr != nil {
		user, userErr = nil, fmt.Errorf("%s: %w", Path(home), userErr)
	}
	out := map[string]Profile{}
	for i, d := range []conf.Doc{def, user, local} {
		local := i == 2
		for name, sec := range d {
			if name == "" {
				continue
			}
			// A [profile.<name>] section in the local config is the only layer
			// that can invent a profile, so a typo there would otherwise create
			// a nameless, command-less profile that spawns into a dead pane.
			// Only honour a local-only section when it actually sets a command.
			if _, known := out[name]; local && !known && conf.Str(sec, "command") == "" {
				logx.For("tools").Warn("ignoring local profile section: no command and no such tool profile",
					"profile", name)
				continue
			}
			p := out[name]
			p.Name = name
			apply(&p, sec)
			if p.Patterns == "" {
				p.Patterns = name
			}
			out[name] = p
		}
	}
	for name, p := range out {
		if p.ACPFrom == "" || p.ACPFrom == name {
			continue
		}
		b, ok := out[p.ACPFrom]
		if !ok {
			logx.For("tools").Warn("acp_from names no profile", "profile", name, "acp_from", p.ACPFrom)
			continue
		}
		out[name] = inheritACP(p, b)
	}
	// A profile that runs copilot or agy and sets no acp keys takes the
	// built-in's, so it can run under acp like the tool it runs (ADR-74 (i)).
	for name, p := range out {
		t := p.acpTool()
		if t == "" || t == name || p.HasACP() || p.ACPFrom != "" {
			continue
		}
		if b, ok := out[t]; ok {
			out[name] = inheritACP(p, b)
		}
	}
	// A profile that runs a built-in tool (claude, copilot) and sets no
	// peer_args, hook_args or plugin_args takes that tool's: a user's [claude-work]
	// would otherwise start agents with no fleet_report tool and no status
	// hooks. An explicit [] keeps them off. The same goes for model_args
	// and default_model (ADR-100).
	for name, p := range out {
		t := filepath.Base(p.Command)
		b, ok := out[t]
		if t == name || !ok {
			continue
		}
		// The plugin carries the hooks and (plugin_mcp) fleet-peer, so it
		// is inherited only by a profile that set neither peer_args nor
		// hook_args: an opt-out ([]) or its own peer server stays as set.
		if p.PluginArgs == nil && p.PeerArgs == nil && p.HookArgs == nil {
			p.PluginArgs, p.PluginMCP = b.PluginArgs, b.PluginMCP
		}
		if p.PeerArgs == nil {
			p.PeerArgs = b.PeerArgs
		}
		if p.HookArgs == nil {
			p.HookArgs = b.HookArgs
		}
		if p.ContextArgs == nil { // effort, skills and compaction per level (ADR-195); {} opts out
			p.ContextArgs = b.ContextArgs
		}
		if p.ReadOnlyArgs == nil {
			p.ReadOnlyArgs = b.ReadOnlyArgs
		}
		if p.UserMCPConfig == "" {
			p.UserMCPConfig = b.UserMCPConfig
		}
		if p.UserMCPOff == nil {
			p.UserMCPOff = b.UserMCPOff
		}
		if p.ModelArgs == nil {
			p.ModelArgs = b.ModelArgs
		}
		// model_family comes only with default_model, so an own
		// default_model is never overridden by the base's family.
		if p.DefaultModel == "" {
			p.DefaultModel = b.DefaultModel
			if p.ModelFamily == "" {
				p.ModelFamily = b.ModelFamily
			}
		}
		if p.PromptNote == "" {
			p.PromptNote = b.PromptNote
		}
		if p.EffortPrefix == "" {
			p.EffortPrefix = b.EffortPrefix
		}
		out[name] = p
	}
	checkCaps(out)
	return out, userErr
}

// inheritACP fills the acp keys p leaves unset from b (acp_from).
func inheritACP(p, b Profile) Profile {
	if p.ACP == nil {
		p.ACP = b.ACP
	}
	if p.ACPModeArgs == nil {
		p.ACPModeArgs = b.ACPModeArgs
	}
	if p.ACPCommand == nil {
		p.ACPCommand = b.ACPCommand
	}
	if p.ACPModes == nil {
		p.ACPModes = b.ACPModes
	}
	if p.ACPEnvVars == nil {
		p.ACPEnvVars = b.ACPEnvVars
	}
	if p.ACPMCP == "" {
		p.ACPMCP = b.ACPMCP
	}
	if p.ACPUnsetEnv == nil {
		p.ACPUnsetEnv = b.ACPUnsetEnv
	}
	if p.ACPMeta == "" {
		p.ACPMeta = b.ACPMeta
	}
	if p.ACPSteer == "" {
		p.ACPSteer = b.ACPSteer
	}
	if p.ACPModelEnv == "" {
		p.ACPModelEnv = b.ACPModelEnv
	}
	return p
}

// apply overlays one TOML section onto a profile; absent keys are left alone.
func apply(p *Profile, sec map[string]conf.Value) {
	if v := conf.Str(sec, "command"); v != "" {
		p.Command = v
	}
	if v, ok := sec["args"]; ok {
		p.Args, _ = v.([]string)
	}
	if v := conf.Map(sec, "env"); v != nil {
		p.Env = v
	}
	if v, ok := sec["launch_id"]; ok {
		p.LaunchID, _ = v.([]string)
	}
	if v, ok := sec["resume"]; ok {
		p.Resume, _ = v.([]string)
	}
	if v := conf.Str(sec, "patterns"); v != "" {
		p.Patterns = v
	}
	if v := conf.Str(sec, "family"); v != "" {
		p.FamilyKey = v
	}
	if v, ok := sec["session_path"]; ok {
		p.SessionPath, _ = v.(string)
	}
	if v, ok := sec["subagent_log"]; ok {
		p.SubagentLog, _ = v.(string)
	}
	if v, ok := sec["prompt_args"]; ok {
		p.PromptArgs, _ = v.([]string)
	}
	if v := conf.Map(sec, "mode_args"); v != nil {
		p.ModeArgs = splitModes(v)
	}
	if v := conf.Map(sec, "context_args"); v != nil {
		p.ContextArgs = splitModes(v)
	}
	if v, ok := sec["readonly_args"]; ok {
		p.ReadOnlyArgs, _ = v.([]string)
		if p.ReadOnlyArgs == nil {
			p.ReadOnlyArgs = []string{}
		}
	}
	if v := conf.Map(sec, "mode_keys"); v != nil {
		p.ModeKeys = splitModes(v)
	}
	if v, ok := sec["ready"]; ok {
		p.Ready, _ = v.(string)
	}
	if v, ok := sec["peer_args"]; ok {
		p.PeerArgs, _ = v.([]string)
	}
	if v, ok := sec["hook_args"]; ok {
		p.HookArgs, _ = v.([]string)
	}
	if v, ok := sec["plugin_args"]; ok {
		p.PluginArgs, _ = v.([]string)
		if p.PluginArgs == nil {
			p.PluginArgs = []string{}
		}
	}
	if v, ok := conf.Bool(sec, "native_binary"); ok {
		p.NativeBinary = v
	}
	if v, ok := conf.Bool(sec, "plugin_mcp"); ok {
		p.PluginMCP = v
	}
	if v, ok := sec["user_mcp_config"]; ok {
		p.UserMCPConfig, _ = v.(string)
	}
	if v, ok := sec["user_mcp_off"]; ok {
		p.UserMCPOff, _ = v.([]string)
		if p.UserMCPOff == nil {
			p.UserMCPOff = []string{}
		}
	}
	if v, ok := sec["acp"]; ok {
		p.ACP, _ = v.([]string)
	}
	if v := conf.Str(sec, "driver"); v != "" {
		p.Driver = v
	}
	if v := conf.Map(sec, "acp_mode_args"); v != nil {
		p.ACPModeArgs = splitModes(v)
	}
	if v, ok := sec["acp_command"]; ok {
		p.ACPCommand, _ = v.([]string)
	}
	if v := conf.Map(sec, "acp_modes"); v != nil {
		p.ACPModes = v
	}
	if v := conf.Map(sec, "acp_env"); v != nil {
		p.ACPEnvVars = v
	}
	if v, ok := sec["acp_mcp"]; ok {
		p.ACPMCP, _ = v.(string)
	}
	if v := conf.Str(sec, "acp_steer"); v != "" {
		p.ACPSteer = v
	}
	if v, ok := sec["acp_unset_env"]; ok {
		p.ACPUnsetEnv, _ = v.([]string)
	}
	if v, ok := sec["acp_from"]; ok {
		p.ACPFrom, _ = v.(string)
	}
	if v, ok := sec["acp_meta"]; ok {
		p.ACPMeta, _ = v.(string)
	}
	if v, ok := sec["model_args"]; ok {
		p.ModelArgs, _ = v.([]string)
	}
	if v, ok := sec["default_model"]; ok {
		p.DefaultModel, _ = v.(string)
	}
	if v, ok := sec["model_family"]; ok {
		p.ModelFamily, _ = v.(string)
	}
	if v, ok := sec["acp_model_env"]; ok {
		p.ACPModelEnv, _ = v.(string)
	}
	if v, ok := sec["prompt_note"]; ok {
		p.PromptNote, _ = v.(string)
	}
	if v, ok := sec["effort_prefix"]; ok {
		p.EffortPrefix, _ = v.(string)
	}
	if v, ok := sec["capabilities"]; ok {
		p.Capabilities, _ = v.([]string)
		if p.Capabilities == nil { // [] = none, not the family's
			p.Capabilities = []string{}
		}
	}
	if v := conf.Str(sec, "install"); v != "" {
		p.Install = v
	}
}

// splitModes turns an inline table of mode -> "a b c" into mode -> ["a","b","c"].
// The conf TOML subset types inline tables as map[string]string, so a whole arg
// list is written as one space-separated string. Limitation (documented in
// DESIGN.md §4, README.md and examples/config.toml.example): an argument that
// itself contains a space cannot be expressed this way.
func splitModes(m map[string]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range m {
		out[k] = strings.Fields(v)
	}
	return out
}

// Names returns sorted profile names.
func Names(ps map[string]Profile) []string {
	var n []string
	for k := range ps {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// Vars are substituted into command and args. PeerMCP and PeerMCPClaude are
// the peer MCP configs (see PeerMCP); when both are empty PeerArgs are left
// out. Hooks is the status-hook settings (see ClaudeHooks); when empty
// HookArgs are left out.
//
// MCPOff are the user's global MCP servers to switch off with UserMCPOff
// (see UserMCP). Plugin is the agent's fleet plugin dir (see WithPlugin);
// when empty PluginArgs are left out.
type Vars struct {
	Fleet, Name, ID, PeerMCP, PeerMCPClaude, Hooks string
	MCPOff                                         []string
	Plugin                                         string
}

func (v Vars) expand(s string) string {
	return strings.NewReplacer("{fleet}", v.Fleet, "{name}", v.Name, "{id}", v.ID,
		"{peer_mcp_claude}", v.PeerMCPClaude, "{peer_mcp}", v.PeerMCP, "{hooks}", v.Hooks,
		"{plugin}", v.Plugin).Replace(s)
}

// WithPlugin returns v loading the plugin dir for profile p: its hooks
// replace the hook settings, and with plugin_mcp its .mcp.json replaces the
// peer args (ADR-99). Call Fenced after it.
func (v Vars) WithPlugin(dir string, p Profile) Vars {
	v.Plugin, v.Hooks = dir, ""
	if p.PluginMCP {
		v.PeerMCP, v.PeerMCPClaude = "", ""
	}
	return v
}

// hookEvents are the Claude Code events worth a status update: the turn
// ending, a prompt or idle nudge, and the start of work. More would only
// repeat "working".
var hookEvents = []string{"Stop", "Notification", "UserPromptSubmit", "PreToolUse", "SessionStart"}

// ClaudeHooks is a Claude Code settings document that calls
// `exe hook <event> --agent name` on each of hookEvents. It is passed to
// `claude --settings`, which merges it over the user's own settings for that
// one process only (ADR-49): fleet never edits ~/.claude/settings.json.
func ClaudeHooks(exe, name string) string { return ClaudeSettings(exe, name, "") }

// ClaudeSettings is ClaudeHooks plus, when fence names a dir, the write
// fence (ADR-79): Write, Edit and NotebookEdit refuse paths outside the
// working dir and the fence dirs, in every permission mode. The first is the
// agent's <repo>.wt/ dir, so its own worktree and a throwaway one beside it
// stay writable and the main checkout, home and other repos do not; the
// rest are fleet's own files the agent edits, such as its todo list's dir
// (ADR-283).
func ClaudeSettings(exe, name string, fence ...string) string {
	hooks := map[string]any{}
	for _, e := range hookEvents {
		cmd := map[string]any{"type": "command",
			"command": Quote(exe) + " hook " + strings.ToLower(e) + " --agent " + Quote(name)}
		hooks[e] = []any{map[string]any{"hooks": []any{cmd}}}
	}
	doc := map[string]any{"hooks": hooks}
	if ds := fenceDirs(fence); ds != nil {
		doc["permissions"] = map[string]any{"blockWritesOutsideWorkingDirectories": true,
			"additionalDirectories": ds}
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

// ClaudeFence is the Claude settings document with the write fence for
// fence and no hooks, for an agent whose hooks are in its plugin (ADR-99);
// "" when fence names no dir.
func ClaudeFence(fence ...string) string {
	ds := fenceDirs(fence)
	if ds == nil {
		return ""
	}
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{
		"blockWritesOutsideWorkingDirectories": true, "additionalDirectories": ds}})
	return string(b)
}

// fenceDirs is the fence's non-empty dirs, nil when its first, the
// worktree dir, is "": no fence at all.
func fenceDirs(fence []string) []string {
	if len(fence) == 0 || fence[0] == "" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(fence), func(d string) bool { return d == "" })
}

// Fenced returns v with the Claude settings carrying the write fence for
// dirs (see ClaudeSettings); with a plugin, the fence alone (ClaudeFence).
func (v Vars) Fenced(dirs ...string) Vars {
	switch {
	case v.Plugin != "":
		v.Hooks = ClaudeFence(dirs...)
	case fenceDirs(dirs) != nil:
		v.Hooks = ClaudeSettings(v.Fleet, v.Name, dirs...)
	}
	return v
}

// PeerMCP returns the one-server MCP configs that run `exe mcp --agent name`
// as "fleet-peer": copilot's schema (type local, tools) and Claude's (stdio).
func PeerMCP(exe, name string) (copilot, claude string) {
	args := []string{"mcp", "--agent", name}
	cp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fleet-peer": map[string]any{
		"type": "local", "command": exe, "args": args, "tools": []string{"*"}}}})
	cl, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fleet-peer": map[string]any{
		"type": "stdio", "command": exe, "args": args}}})
	return string(cp), string(cl)
}

// AgentVars are the Vars for launching agent name: fleet exe, id, peer MCP
// and status hooks.
func AgentVars(exe, name, id string) Vars {
	cp, cl := PeerMCP(exe, name)
	return Vars{Fleet: exe, Name: name, ID: id, PeerMCP: cp, PeerMCPClaude: cl, Hooks: ClaudeHooks(exe, name)}
}

// Launch describes everything beyond the profile that shapes one command line.
type Launch struct {
	Resume bool   // use Resume args instead of LaunchID
	Mode   string // name of a ModeArgs/ModeKeys entry; "" = the tool's default
	// Context is a ContextArgs key (an effort level or "leader"); a key the
	// profile lacks adds nothing.
	Context string
	// ReadOnly adds the profile's ReadOnlyArgs (ADR-209); check
	// CanReadOnly first, Argv does not refuse.
	ReadOnly bool
	Extra    []string // extra args from local preferences
	Prompt   string   // initial prompt, delivered via PromptArgs when the profile has them
	// NoPromptArgs forbids carrying the prompt in argv even when the profile
	// has PromptArgs. Set when auto_submit is off: `copilot -i <prompt>`
	// submits the prompt itself, so honouring "paste but don't press Enter"
	// means falling back to the paste path.
	NoPromptArgs bool
}

// Argv builds the launch argv. embedded reports whether the prompt was placed
// in the argv (PromptArgs); when false the caller must paste it after the pane
// is ready. An unknown mode is ignored (see Profile.HasMode).
//
// The order is fixed and shared with ACPArgv (peer MCP, plugin, user MCP
// off, then the rest), and every list in it is sorted or constant, so two
// agents of one profile differ only in per-agent values (name, id, paths,
// prompt) and share the tool's cached prompt prefix.
func (p Profile) Argv(v Vars, l Launch) (argv []string, embedded bool) {
	argv = []string{p.command(v)}
	if v.PeerMCP != "" || v.PeerMCPClaude != "" {
		for _, a := range p.PeerArgs {
			argv = append(argv, v.expand(a))
		}
	}
	if v.Plugin != "" {
		for _, a := range p.PluginArgs {
			argv = append(argv, v.expand(a))
		}
	}
	argv = append(argv, p.userMCPOffArgs(v.MCPOff)...)
	if v.Hooks != "" {
		for _, a := range p.HookArgs {
			argv = append(argv, v.expand(a))
		}
	}
	for _, a := range p.Args {
		argv = append(argv, v.expand(a))
	}
	for _, a := range p.ModeArgs[l.Mode] {
		argv = append(argv, v.expand(a))
	}
	for _, a := range p.ContextArgs[l.Context] {
		argv = append(argv, v.expand(a))
	}
	if l.ReadOnly {
		argv = append(argv, p.ReadOnlyArgs...)
	}
	switch {
	case l.Resume:
		for _, a := range p.Resume {
			argv = append(argv, v.expand(a))
		}
	case v.ID != "":
		for _, a := range p.LaunchID {
			argv = append(argv, v.expand(a))
		}
	}
	argv = append(argv, l.Extra...)
	if l.Prompt != "" && len(p.PromptArgs) > 0 && !l.NoPromptArgs {
		for _, a := range p.PromptArgs {
			argv = append(argv, strings.ReplaceAll(v.expand(a), "{prompt}", l.Prompt))
		}
		embedded = true
	}
	return argv, embedded
}

// ACPArgv builds the argv that starts the profile's ACP server for the acp
// driver (ADR-74): command, peer MCP args, the profile's args, its ACP args,
// the ACP mode args, the context args and the extra args. No launch id,
// resume or prompt args: the host carries the session and the prompt over
// ACP, and no hook args: the host writes the status itself. The plugin args
// follow the peer args (ADR-99). With an acp_command (ADR-76) it is that
// command, the ACP args and the ACP mode args only: the rest are the tool's
// own flags, which an adapter doesn't take (it gets the plugin through
// SessionMeta).
func (p Profile) ACPArgv(v Vars, l Launch) []string {
	var argv []string
	add := func(as []string) {
		for _, a := range as {
			argv = append(argv, v.expand(a))
		}
	}
	if len(p.ACPCommand) > 0 {
		add(p.ACPCommand)
		add(p.ACP)
		add(p.ACPModeArgs[l.Mode])
		return argv
	}
	argv = []string{p.command(v)}
	if (v.PeerMCP != "" || v.PeerMCPClaude != "") && !p.ACPSessionMCP() {
		add(p.PeerArgs)
	}
	if v.Plugin != "" {
		add(p.PluginArgs)
	}
	argv = append(argv, p.userMCPOffArgs(v.MCPOff)...)
	add(p.Args)
	add(p.ACP)
	add(p.ACPModeArgs[l.Mode])
	add(p.ContextArgs[l.Context])
	if l.ReadOnly {
		argv = append(argv, p.ReadOnlyArgs...)
	}
	return append(argv, l.Extra...)
}

// CanReadOnly reports whether the profile can start a read-only agent on
// the acp driver (acp) or tmux: it has readonly_args, and they reach the
// tool, which an acp_command adapter's argv does not (ADR-209).
func (p Profile) CanReadOnly(acp bool) bool {
	return len(p.ReadOnlyArgs) > 0 && (!acp || len(p.ACPCommand) == 0)
}

// HasACPMode reports whether the profile knows the named mode under the acp
// driver.
func (p Profile) HasACPMode(mode string) bool {
	if mode == "" {
		return true
	}
	_, ok := p.ACPModeArgs[mode]
	_, ok2 := p.ACPModes[mode]
	return ok || ok2
}

// SessionGlob returns SessionPath with {id} substituted and a leading ~ expanded.
func (p Profile) SessionGlob(id string) string { return expandPath(p.SessionPath, id) }

// SubagentLogPath returns SubagentLog for a session id ("" when unset or id is empty).
func (p Profile) SubagentLogPath(id string) string {
	if p.SubagentLog == "" || id == "" {
		return ""
	}
	return expandPath(p.SubagentLog, id)
}

func expandPath(s, id string) string {
	g := strings.ReplaceAll(s, "{id}", id)
	if g == "~" || strings.HasPrefix(g, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			g = home + g[1:]
		}
	}
	return g
}

// SessionMatches returns the paths where the session id is stored (nil when
// SessionPath is unset or nothing matches).
func (p Profile) SessionMatches(id string) []string {
	if p.SessionPath == "" || id == "" {
		return nil
	}
	m, _ := filepath.Glob(p.SessionGlob(id))
	return m
}

// ShellCommand wraps argv into `bash -lc 'exec ...'` so login PATH applies
// (aliases don't work in non-interactive spawns; profiles replace them).
func ShellCommand(argv []string) string { return ShellCommandFile(argv, "", "") }

// ShellCommandFile is ShellCommand with prompt, wherever an argument holds
// it, read from file by the shell at launch ("$(cat file)"), so a long first
// prompt does not make the tmux command too long (ADR-251). The shell drops
// the prompt's trailing newlines.
func ShellCommandFile(argv []string, prompt, file string) string {
	sub := `"$(cat ` + Quote(file) + `)"`
	q := make([]string, len(argv))
	for i, a := range argv {
		parts := []string{a}
		if prompt != "" {
			parts = strings.Split(a, prompt)
		}
		for j, s := range parts {
			parts[j] = Quote(s)
		}
		q[i] = strings.Join(parts, sub)
	}
	return "bash -lc " + Quote("exec "+strings.Join(q, " "))
}

// EnvList returns KEY=VAL pairs including a PATH with ~/.local/bin first.
func (p Profile) EnvList() []string {
	home, _ := os.UserHomeDir()
	var out []string
	keys := make([]string, 0, len(p.Env))
	for k := range p.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+os.ExpandEnv(p.Env[k]))
	}
	return append(out, "PATH="+filepath.Join(home, ".local/bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Quote single-quotes s for sh.
func Quote(s string) string {
	safe := func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || r == '=' || r == ':' || r == '{' || r == '}' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Silent makes sh a quiet tmux run-shell -b command: no output and exit 0.
// tmux shows a failing command's exit status in view mode over a pane (the
// wall), even when its output goes to /dev/null.
func Silent(sh string) string { return sh + " >/dev/null 2>&1 || true" }

// NewUUID returns a random v4 UUID.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

package tools

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/logx"
)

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
	out := layer(def, user, local)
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
		if b, ok := out[t]; ok && t != name {
			out[name] = inheritTool(p, b)
		}
	}
	checkCaps(out)
	return out, userErr
}

// layer overlays the built-in, user and local docs into profiles.
func layer(docs ...conf.Doc) map[string]Profile {
	out := map[string]Profile{}
	for i, d := range docs {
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
	return out
}

// inheritTool fills what p leaves unset from b, the built-in profile of
// the tool p runs.
func inheritTool(p, b Profile) Profile {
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
	if p.WorkerEnv == nil {
		p.WorkerEnv = b.WorkerEnv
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
	if p.ModelAliases == nil {
		p.ModelAliases = b.ModelAliases
	}
	if p.ModelDropArgs == nil {
		p.ModelDropArgs = b.ModelDropArgs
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
	if p.Brief == "" {
		p.Brief = b.Brief
	}
	return p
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
	setStr(sec, "command", &p.Command)
	setRaw(sec, "args", &p.Args)
	setMap(sec, "env", &p.Env)
	setMap(sec, "worker_env", &p.WorkerEnv)
	setRaw(sec, "launch_id", &p.LaunchID)
	setRaw(sec, "resume", &p.Resume)
	setStr(sec, "patterns", &p.Patterns)
	setStr(sec, "family", &p.FamilyKey)
	setRaw(sec, "session_path", &p.SessionPath)
	setRaw(sec, "subagent_log", &p.SubagentLog)
	setRaw(sec, "prompt_args", &p.PromptArgs)
	setModes(sec, "mode_args", &p.ModeArgs)
	setStr(sec, "default_mode", &p.DefaultMode)
	setModes(sec, "context_args", &p.ContextArgs)
	setList(sec, "readonly_args", &p.ReadOnlyArgs)
	setModes(sec, "mode_keys", &p.ModeKeys)
	setRaw(sec, "ready", &p.Ready)
	setRaw(sec, "peer_args", &p.PeerArgs)
	setRaw(sec, "hook_args", &p.HookArgs)
	setList(sec, "plugin_args", &p.PluginArgs)
	setBool(sec, "native_binary", &p.NativeBinary)
	setBool(sec, "plugin_mcp", &p.PluginMCP)
	setRaw(sec, "user_mcp_config", &p.UserMCPConfig)
	setList(sec, "user_mcp_off", &p.UserMCPOff)
	setRaw(sec, "acp", &p.ACP)
	setStr(sec, "driver", &p.Driver)
	setModes(sec, "acp_mode_args", &p.ACPModeArgs)
	setRaw(sec, "acp_command", &p.ACPCommand)
	setMap(sec, "acp_modes", &p.ACPModes)
	setMap(sec, "acp_env", &p.ACPEnvVars)
	setRaw(sec, "acp_mcp", &p.ACPMCP)
	setStr(sec, "acp_steer", &p.ACPSteer)
	setRaw(sec, "acp_unset_env", &p.ACPUnsetEnv)
	setRaw(sec, "acp_from", &p.ACPFrom)
	setRaw(sec, "acp_meta", &p.ACPMeta)
	setRaw(sec, "model_args", &p.ModelArgs)
	setRaw(sec, "default_model", &p.DefaultModel)
	setRaw(sec, "model_family", &p.ModelFamily)
	setMap(sec, "model_aliases", &p.ModelAliases)
	setModes(sec, "model_drop_args", &p.ModelDropArgs)
	setRaw(sec, "acp_model_env", &p.ACPModelEnv)
	setRaw(sec, "prompt_note", &p.PromptNote)
	setRaw(sec, "effort_prefix", &p.EffortPrefix)
	setStr(sec, "brief", &p.Brief)
	setList(sec, "capabilities", &p.Capabilities) // [] = none, not the family's
	setStr(sec, "install", &p.Install)
	setList(sec, "reported_tokens", &p.ReportedTokens)
}

// setStr sets dst to a key's string when it is not empty.
func setStr(sec map[string]conf.Value, key string, dst *string) {
	if v := conf.Str(sec, key); v != "" {
		*dst = v
	}
}

// setRaw sets dst to a present key's value, or to T's zero value when the
// value has another type.
func setRaw[T any](sec map[string]conf.Value, key string, dst *T) {
	if v, ok := sec[key]; ok {
		*dst, _ = v.(T)
	}
}

// setList is setRaw for a list where a present key never leaves nil:
// an explicit [] opts out of what the profile would otherwise inherit.
func setList(sec map[string]conf.Value, key string, dst *[]string) {
	if v, ok := sec[key]; ok {
		*dst, _ = v.([]string)
		if *dst == nil {
			*dst = []string{}
		}
	}
}

func setMap(sec map[string]conf.Value, key string, dst *map[string]string) {
	if v := conf.Map(sec, key); v != nil {
		*dst = v
	}
}

func setModes(sec map[string]conf.Value, key string, dst *map[string][]string) {
	if v := conf.Map(sec, key); v != nil {
		*dst = splitModes(v)
	}
}

func setBool(sec map[string]conf.Value, key string, dst *bool) {
	if v, ok := conf.Bool(sec, key); ok {
		*dst = v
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

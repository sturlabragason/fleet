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
//
//nolint:gocognit,gocyclo // moved as is from tools.go; splitting it is a separate change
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
//
//nolint:gocognit,gocyclo // moved as is from tools.go; splitting it is a separate change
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

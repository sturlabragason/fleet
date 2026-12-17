package tools

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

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

// KeyringWait puts `fleet keyring-wait --` in front of argv when the profile
// keeps its sign-in in the desktop keyring, so the pane starts the tool only
// once the keyring is unlocked (ADR-347).
func KeyringWait(p Profile, exe string, argv []string) []string {
	if !p.Can(CapKeyring) || exe == "" {
		return argv
	}
	return append([]string{exe, "keyring-wait", "--"}, argv...)
}

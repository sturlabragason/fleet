package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mcp"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

// Choosing and swapping the admiral's tool profile (DESIGN §6.10, ADR-27).

// resolveAdmiralProfile picks the admiral profile: explicit flag > env
// FLEET_ADMIRAL_PROFILE > FLEET_SUPERVISOR_PROFILE > last choice > config >
// copilot. Names from env, last choice or config that are no longer profiles
// are skipped with a warning; an unknown explicit name is an error.
func resolveAdmiralProfile(explicit string, profiles map[string]tools.Profile, env func(string) string, persisted, config string) (string, []string, error) {
	if explicit != "" {
		if _, ok := profiles[explicit]; !ok {
			return "", nil, fmt.Errorf("no profile %q (have %s)", explicit, strings.Join(tools.Names(profiles), ", "))
		}
		return explicit, nil, nil
	}
	var warns []string
	for _, c := range []struct{ from, name string }{
		{"FLEET_ADMIRAL_PROFILE", env("FLEET_ADMIRAL_PROFILE")},
		{"FLEET_SUPERVISOR_PROFILE", env("FLEET_SUPERVISOR_PROFILE")},
		{"last choice", persisted},
		{"[admiral] profile", config},
	} {
		n := strings.TrimSpace(c.name)
		if n == "" {
			continue
		}
		if _, ok := profiles[n]; ok {
			return n, warns, nil
		}
		warns = append(warns, fmt.Sprintf("admiral profile %q (%s) is not a profile; skipped", n, c.from))
	}
	return "copilot", warns, nil
}

// resolveAdmiralOf is resolveAdmiralProfile with no flag, for one admiral:
// its own last choice or registry profile; main also reads the env and
// config. Warnings go to the log and the status line.
func resolveAdmiralOf(f *fleet.Fleet, adm string) string {
	if adm != supervisor.Main {
		if a, ok := supervisor.Find(f.Home, adm); ok && a.Profile != "" {
			if _, ok := f.Profiles[a.Profile]; ok {
				return a.Profile
			}
		}
	}
	prof, warns, _ := resolveAdmiralProfile("", f.Profiles, os.Getenv, supervisor.LoadChoiceOf(f.Home, adm), f.Prefs.AdmiralProfile())
	warnAdmiral(f, warns)
	return prof
}

func warnAdmiral(f *fleet.Fleet, warns []string) {
	for _, w := range warns {
		logx.For("admiral").Warn(w)
		if f.T.HasSession(fleet.Session) {
			display(f, w)
		}
	}
}

// admiralMCPArgsOf wires the fleet MCP server into the admiral per CLI:
// copilot-pattern profiles get the lean supervisor flags, claude-pattern
// ones an --mcp-config with fleet (stdio), no built-in tools (--tools "")
// and the fleet tools pre-approved (ADR-135). --allowedTools is written with
// = so the variadic option can't swallow a positional boot prompt after it.
// It wires the fleet MCP server of admiral adm, whose args carry
// --admiral adm (main included), so it never has to guess who it serves
// (DESIGN §6.12). Claude gets the config inline. Copilot reads the workspace
// .mcp.json of the dir it starts in: main keeps the shared supervisor/.mcp.json
// (an untagged admiral pane is main), and any other admiral gets its own copy
// in its directory under home, written by admiralLaunchOf, and is started there, so its
// config holds the only "fleet" server rather than racing a same-named one.
// FLEET_ADMIRAL_NAME and the pane tag back it up.
func admiralMCPArgsOf(p tools.Profile, exe, home, adm string) []string {
	mcpArgs := []string{"mcp", "--admiral", adm}
	switch p.Family() {
	case tools.FamilyCopilot:
		return supervisorMCPArgs(p)
	case tools.FamilyClaude:
		// --strict-mcp-config: fleet is its only MCP server, as for copilot.
		// --tools "": no Bash, Read, Edit, Write or any other built-in, the
		// match of copilot's --available-tools fleet (ADR-135).
		// The rules go in as a system prompt file: Claude Code cuts MCP
		// server instructions at about 4 KB (ADR-86).
		if home != "" {
			mcpArgs = append(mcpArgs, "--rules-in-prompt")
		}
		cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fleet": map[string]any{
			"type": "stdio", "command": exe, "args": mcpArgs}}})
		out := []string{"--mcp-config", string(cfg), "--strict-mcp-config", "--tools", "", "--allowedTools=mcp__fleet"}
		if home != "" {
			out = append(out, "--append-system-prompt-file", admiralRulesPath(home, adm))
		}
		return out
	}
	return nil
}

// admiralRulesPath is the admiral rules file a claude admiral reads as its
// system prompt (ADR-86).
func admiralRulesPath(home, adm string) string {
	return filepath.Join(supervisor.DirOf(home, adm), "rules.md")
}

// writeAdmiralRules writes the admiral rules for a claude admiral, fresh
// from this binary on every launch.
func writeAdmiralRules(home, adm string) error {
	path := admiralRulesPath(home, adm)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(mcp.Instructions), 0o600)
}

// claudeAdmiralEnv loads every fleet tool up front (no ToolSearch deferral,
// which hid the fleet tools' schemas) and keeps the user's claude.ai
// connectors out of the admiral (ADR-86). It asks for the one-hour prompt
// cache: admiral wakes are often more than five minutes apart (ADR-93). No
// CLAUDE.md and no auto-memory, the match of copilot's
// --no-custom-instructions: those are coding instructions for a worker, and
// with no file tools the admiral keeps its memory with fleet_note (ADR-135).
var claudeAdmiralEnv = []string{"ENABLE_TOOL_SEARCH=false", "ENABLE_CLAUDEAI_MCP_SERVERS=false", "ENABLE_PROMPT_CACHING_1H=1",
	"CLAUDE_CODE_DISABLE_CLAUDE_MDS=1", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}

// writeAdmiralMCP writes <admiral dir>/.mcp.json for a copilot admiral and
// returns its path. deferTools "never" keeps the fleet tools in the initial
// tool list, copilot's match of claudeAdmiralEnv's ENABLE_TOOL_SEARCH=false:
// deferred, a quarter of admiral calls were tool lookups (ADR-241).
func writeAdmiralMCP(home, exe, adm string) (string, error) {
	dir := supervisor.DirOf(home, adm)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	cfg, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"fleet": map[string]any{
		"type": "local", "command": exe, "args": []string{"mcp", "--admiral", adm}, "tools": []string{"*"},
		"deferTools": "never"}}}, "", "  ")
	path := filepath.Join(dir, ".mcp.json")
	return path, os.WriteFile(path, append(cfg, '\n'), 0o600)
}

// mcpCapable: the admiral gets fleet tools under this profile.
func mcpCapable(p tools.Profile) bool { return p.Can(tools.CapAdmiralMCP) }

// parseUpArgs parses `fleet up [--no-attach] [--admiral-profile NAME]
// [--monitors 1|2]`. monitors is 0 when the flag is not given.
func parseUpArgs(args []string) (noAttach bool, prof string, monitors int, err error) {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	na := fs.Bool("no-attach", false, "start without attaching")
	ap := fs.String("admiral-profile", "", "tool profile for the admiral")
	sp := fs.String("supervisor-profile", "", "deprecated: use --admiral-profile")
	mo := fs.Int("monitors", 0, "1: one window; 2: admiral and overview here, the wall in a second terminal")
	if err := fs.Parse(args); err != nil {
		return false, "", 0, err
	}
	if fs.NArg() > 0 {
		return false, "", 0, fmt.Errorf("usage: %s", upUsage)
	}
	if *mo < 0 || *mo > 2 {
		return false, "", 0, fmt.Errorf("--monitors is 1 or 2, got %d", *mo)
	}
	if *sp != "" {
		fmt.Fprintln(os.Stderr, "fleet: --supervisor-profile is deprecated; use --admiral-profile")
		if *ap == "" {
			*ap = *sp
		}
	}
	return *na, *ap, *mo, nil
}

const upUsage = "fleet up [--no-attach] [--no-anim] [--admiral-profile NAME] [--monitors 1|2]"

// topLevelProfile handles `fleet --admiral-profile NAME [up ...]`: the flag
// alone means up; with up it is passed on; any other command is an error.
func topLevelProfile(args []string) ([]string, error) {
	var fl []string
	for len(args) > 0 {
		name, val, eq := strings.Cut(args[0], "=")
		if name != "--admiral-profile" && name != "--supervisor-profile" {
			break
		}
		if !eq {
			if len(args) < 2 {
				return nil, fmt.Errorf("%s needs a profile name", name)
			}
			val, args = args[1], args[1:]
		}
		args = args[1:]
		fl = []string{name, val}
	}
	switch {
	case fl == nil:
		return args, nil
	case len(args) == 0:
		return append([]string{"up"}, fl...), nil
	case args[0] == "up":
		return append(append([]string{"up"}, fl...), args[1:]...), nil
	}
	return nil, fmt.Errorf("%s only applies to fleet up, not %q", fl[0], args[0])
}

// runningAdmiral is the profile the admiral runs under now.
func runningAdmiral(f *fleet.Fleet, s supervisor.Session) string {
	return runningAdmiralOf(f, supervisor.Main, s)
}

func runningAdmiralOf(f *fleet.Fleet, adm string, s supervisor.Session) string {
	if _, ok := f.Profiles[s.Profile]; ok {
		return s.Profile
	}
	return resolveAdmiralOf(f, adm)
}

// cmdAdmiralProfile: `fleet admiral profile [NAME | --pick]`.
func cmdAdmiralProfile(f *fleet.Fleet, args []string) error {
	adm, args, err := nameFlag(f, args)
	if err != nil {
		return err
	}
	cur := runningAdmiralOf(f, adm, supervisor.CurrentOf(f.Home, f.T, mainTarget(), adm))
	switch {
	case len(args) == 0:
		fmt.Print(profileList(f, cur))
		return nil
	case len(args) == 1 && args[0] == "--pick":
		return cmdAdmiralPick(f, adm, cur)
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		name := args[0]
		if p, ok := f.Profiles[name]; ok && !mcpCapable(p) {
			fmt.Fprintf(os.Stderr, "fleet: warning: profile %s (family %s) gets no fleet MCP tools as admiral\n", name, p.Family())
		}
		return runSwapOf(f, adm, name)
	}
	return fmt.Errorf("usage: fleet admiral profile [--name ADMIRAL] [NAME | --pick]")
}

// cmdAdmiralRestart: `fleet admiral restart`, a same-profile resume.
func cmdAdmiralRestart(f *fleet.Fleet, args []string) error {
	adm, args, err := nameFlag(f, args)
	if err != nil || len(args) > 0 {
		return fmt.Errorf("usage: fleet admiral restart [--name ADMIRAL]")
	}
	return restartAdmiralOf(f, adm)
}

// restartAdmiralOf restarts admiral adm on its own profile, resuming its
// session where the profile can.
func restartAdmiralOf(f *fleet.Fleet, adm string) error {
	return runSwapOf(f, adm, runningAdmiralOf(f, adm, supervisor.CurrentOf(f.Home, f.T, mainTarget(), adm)))
}

// profileList prints the active profile and every profile, the active marked.
func profileList(f *fleet.Fleet, cur string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "admiral profile: %s\n", cur)
	for _, n := range tools.Names(f.Profiles) {
		mark := " "
		if n == cur {
			mark = "*"
		}
		fmt.Fprintf(&b, "%s %s\n", mark, n)
	}
	return b.String()
}

func saveChoice(f *fleet.Fleet, name string) { saveChoiceOf(f, supervisor.Main, name) }

func saveChoiceOf(f *fleet.Fleet, adm, name string) {
	if adm != supervisor.Main {
		if err := supervisor.SetProfile(f.Home, adm, name); err != nil {
			logx.For("admiral").Warn("save admiral profile", "admiral", adm, "err", err)
		}
	}
	if err := supervisor.SaveChoiceOf(f.Home, adm, name); err != nil {
		logx.For("admiral").Warn("save profile choice", "err", err)
	}
}

// admiralIntro is what an admiral's tmux pane prints before its tool takes
// the screen: fleet's still mark and one line naming the admiral (ADR-274).
func admiralIntro(exe, name, prof string) [][]string {
	return [][]string{
		{exe, "logo", "--no-anim"},
		{"printf", `\n  fleet · %s · %s · starting…\n`, name, prof},
	}
}

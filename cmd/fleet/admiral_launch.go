package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

// supLaunch is how to start the admiral pane.
type supLaunch struct {
	Cmd, Dir string
	Env      []string
	ID       string // session id, "" if the profile can't set one
	Profile  string
	Paste    string // boot prompt to paste once ready (profile has no prompt_args)
	Driver   string // board.DriverACP: the pane runs `fleet acp-host` (ADR-227)
}

// supervisorCmd builds the admiral command for profile ("": resolved by
// resolveAdmiralOf, DESIGN §6.10). A non-empty boot prompt goes through the
// profile's prompt_args (copilot -i, claude positional), else into Paste.
func supervisorCmd(f *fleet.Fleet, prof, boot string) (supLaunch, error) {
	return supervisorCmdOf(f, supervisor.Main, prof, boot)
}

// supervisorCmdOf is supervisorCmd for admiral adm.
func supervisorCmdOf(f *fleet.Fleet, adm, prof, boot string) (supLaunch, error) {
	if prof == "" {
		prof = resolveAdmiralOf(f, adm)
	}
	return admiralLaunchOf(f, adm, prof, "", boot)
}

// admiralLaunchOf builds the command for admiral adm; a non-empty resumeID
// resumes that session with the profile's resume args instead of starting a
// new one. Its MCP server learns who it serves from --admiral in its own
// config (claude: inline; copilot: the admiral's .mcp.json) and, for a
// non-main admiral, FLEET_ADMIRAL_NAME.
func admiralLaunchOf(f *fleet.Fleet, adm, prof, resumeID, boot string) (supLaunch, error) {
	p, ok := f.Profiles[prof]
	if !ok {
		return supLaunch{}, fmt.Errorf("admiral profile %q not found", prof)
	}
	if err := f.CheckCommand(prof, p, ""); err != nil {
		return supLaunch{}, err
	}
	p, _, err := fleet.AdmiralModel(prof, p)
	if err != nil {
		return supLaunch{}, err
	}
	// Every admiral starts in its own dir under fleet home, outside any git
	// checkout: Copilot puts the cwd's git state in its prompt, so each
	// merge in the repo cost a cold prompt-cache rewrite (ADR-93).
	dir := admiralEnv("DIR")
	if p.Family() == tools.FamilyCopilot {
		// Its own .mcp.json is its only fleet server; without it the
		// admiral would start with no fleet tools at all, so fail instead.
		if _, err := writeAdmiralMCP(f.Home, f.Exe, adm); err != nil {
			return supLaunch{}, fmt.Errorf("admiral %s: write its MCP config: %w", adm, err)
		}
		if adm != supervisor.Main {
			dir = supervisor.DirOf(f.Home, adm)
		}
	}
	if p.Family() == tools.FamilyClaude {
		if err := writeAdmiralRules(f.Home, adm); err != nil {
			return supLaunch{}, fmt.Errorf("admiral %s: write its rules: %w", adm, err)
		}
		if resumeID != "" {
			dir = claudeResumeDir(f, adm, resumeID, dir)
		}
	}
	if dir == "" {
		dir = supervisor.DirOf(f.Home, adm)
		_ = os.MkdirAll(dir, 0o700) // the Stat below falls back to a scratch dir
	}
	if _, err := os.Stat(dir); err != nil {
		// No checkout next to the binary (go install): the admiral works
		// through MCP tools, not files, so any readable dir will do — but not
		// the home directory (ADR-47), which tools treat as a project.
		dir = filepath.Join(logx.Home(), fleet.ScratchRoot, "admiral")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			home, _ := os.UserHomeDir()
			logx.For("up").Warn("admiral scratch dir failed, using home", "err", err, "home", home)
			dir = home
		} else {
			logx.For("up").Info("admiral dir missing, using a scratch dir", "dir", dir)
		}
	}
	// The admiral is a tool too: pre-answer its trust dialog for its dir.
	f.TrustDir(prof, p, dir)
	driver := admiralDriver(f, prof, p)
	id := resumeID
	if id == "" && len(p.LaunchID) > 0 && driver != board.DriverACP {
		id = tools.NewUUID()
	}
	name := "admiral"
	if adm != supervisor.Main {
		name += "-" + adm
	}
	extra := append(admiralMCPArgsOf(p, f.Exe, f.Home, adm), remoteControlArgs(f, adm, p, driver)...)
	var argv []string
	embedded := true // under ACP the host sends the boot prompt itself
	if driver == board.DriverACP {
		if argv, err = f.AdmiralACPArgv(adm, prof, p, tools.Vars{Fleet: f.Exe, Name: name}, dir, resumeID, boot, extra); err != nil {
			return supLaunch{}, fmt.Errorf("admiral %s: %w", adm, err)
		}
	} else {
		argv, embedded = p.Argv(tools.Vars{Fleet: f.Exe, Name: name, ID: id},
			tools.Launch{Resume: resumeID != "", Mode: admiralMode(p), Extra: extra, Prompt: boot})
	}
	argv = tools.KeyringWait(p, f.Exe, argv)
	logx.For("up").Info("admiral", "profile", prof, "dir", dir, "argv", argv, "resume", resumeID != "", "driver", driver)
	sl := supLaunch{Cmd: tools.ShellCommand(argv), Dir: dir, Env: p.EnvList(), ID: id, Profile: prof, Driver: driver}
	if driver != board.DriverACP {
		// The tool's own screen covers it once drawn; until then the pane
		// shows fleet's mark, not a blank (ADR-274).
		sl.Cmd = tools.ShellCommandAfter(admiralIntro(f.Exe, name, prof), argv)
	}
	if p.Family() == tools.FamilyClaude {
		sl.Env = append(sl.Env, claudeAdmiralEnv...)
	}
	if adm != supervisor.Main {
		sl.Env = append(sl.Env, AdmiralEnv+"="+adm)
	}
	if boot != "" && !embedded {
		sl.Paste = boot
	}
	return sl, nil
}

// remoteControlArgs turns Claude Code's Remote Control on for a claude
// admiral in its own pane when [admiral] remote_control names it (ADR-309).
// It goes on the admiral's launch only, never in the profile's settings:
// workers share the profile, and each would register its own remote session.
// Every start, reset, swap, restore and resume builds its argv here.
func remoteControlArgs(f *fleet.Fleet, adm string, p tools.Profile, driver string) []string {
	if p.Family() != tools.FamilyClaude || driver == board.DriverACP || !f.Prefs.RemoteControl(adm) {
		return nil
	}
	return []string{"--remote-control=" + remoteControlName(adm)}
}

// remoteControlName is the session name the Claude app lists the admiral
// under: "fleet admiral", or "fleet admiral <name>" for another admiral.
func remoteControlName(adm string) string {
	if adm == supervisor.Main {
		return "fleet admiral"
	}
	return "fleet admiral " + adm
}

// admiralDriver is board.DriverACP when [admiral] driver = "acp" and the
// profile can run an admiral under `fleet acp-host` (ADR-227), else "": the
// tool's own screen in the pane, as always.
func admiralDriver(f *fleet.Fleet, prof string, p tools.Profile) string {
	if f.Prefs.AdmiralDriver() != prefs.DriverACP {
		return ""
	}
	if !fleet.AdmiralACPCapable(p) {
		logx.For("up").Warn("[admiral] driver = acp needs a copilot profile; this admiral runs in tmux", "profile", prof)
		return ""
	}
	return board.DriverACP
}

// claudeResumeDir is where a claude admiral resumes resumeID: Claude finds a
// session by its project dir, so the dir the session was saved with, or for a
// session saved before ADR-93 the old repo dir (FLEET_ADMIRAL_DIR if set).
func claudeResumeDir(f *fleet.Fleet, adm, resumeID, dir string) string {
	s, ok := supervisor.LoadOf(f.Home, adm)
	if !ok || s.SessionID != resumeID {
		return dir
	}
	if s.Dir != "" {
		if _, err := os.Stat(s.Dir); err == nil {
			return s.Dir
		}
		return dir
	}
	if dir != "" {
		return dir
	}
	return legacyAdmiralDir(f)
}

// legacyAdmiralDir is the admiral dir before ADR-93: supervisor/ in the
// checkout the binary was built in.
func legacyAdmiralDir(f *fleet.Fleet) string {
	return filepath.Join(filepath.Dir(filepath.Dir(f.Exe)), "supervisor")
}

// admiralMode starts the admiral in its tool's interactive mode when the
// profile names one (copilot: --mode interactive). An admiral idles while its
// agents work; in autopilot every idle turn ends in a "not complete yet"
// nudge that buys a full-context turn (ADR-70).
func admiralMode(p tools.Profile) string {
	if _, ok := p.ModeArgs["interactive"]; ok {
		return "interactive"
	}
	return ""
}

// supervisorMCPArgs makes a copilot admiral lean: only the fleet MCP tools
// (loaded from supervisor/.mcp.json) are available and pre-approved, and the
// global instructions and skills are skipped. The admiral rules arrive as
// the fleet MCP server instructions. Measured: ~8k input tokens per turn
// instead of ~160k, and no reading of Go code or shelling out.
// task_complete stays available: it is how a turn ends in autopilot, and
// without it autopilot nudges the admiral until it blocks in fleet_wait
// (ADR-311).
func supervisorMCPArgs(p tools.Profile) []string {
	if p.Family() != tools.FamilyCopilot {
		return nil
	}
	return append([]string{
		"--no-custom-instructions",
		"--allow-all-mcp-server-instructions",
		"--available-tools", "fleet", "task_complete",
		"--allow-tool", "fleet",
		"--disable-builtin-mcps",
	}, disableUserMCPArgs(userMCPConfig())...)
}

func userMCPConfig() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".copilot", "mcp-config.json")
}

// disableUserMCPArgs disables the user's own MCP servers for the admiral so
// their tools don't load (and don't flood the startup "Disabled tools" notice).
// Workers get the same through the profile's user_mcp_off (ADR-91).
func disableUserMCPArgs(path string) []string {
	var args []string
	for _, n := range tools.UserMCPNames(tools.UserMCPServers(path), nil) {
		args = append(args, "--disable-mcp-server", n)
	}
	return args
}

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/fake"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/theme"
)

// loadTheme reads the user's theme files and applies [defaults] theme from
// config.toml, once, before anything renders (ADR-55, ADR-201). An unknown
// name stops fleet, a theme file that does not load falls back to the
// default; a config file that does not parse is left to the command
// that needs it to report, and a theme file's problems to fleet doctor.
func loadTheme() error {
	p, err := prefs.Load()
	if err != nil {
		return nil //nolint:nilerr // a config that does not parse is reported by the command that needs it
	}
	probs, err := theme.LoadDir(prefs.ThemeDir())
	if err != nil {
		logx.For("theme").Warn("user themes not read", "err", err)
	}
	name := strings.ToLower(strings.TrimSpace(p.Theme()))
	if _, ok := theme.Get(name); !ok && probs[name] != nil {
		// The file is there but does not load: draw the default so fleet
		// doctor can still run and say why.
		logx.For("theme").Warn("theme file does not load, using the default", "theme", name, "problems", probs[name])
		name = ""
	}
	return theme.Load(name)
}

// openFleet is fleet.Open; tests point it at a throwaway socket.
var openFleet = fleet.Open

func run(args []string) error {
	args, err := topLevelProfile(args)
	if err != nil {
		return err
	}
	// fleet theme is how a bad [defaults] theme gets fixed, so it runs on
	// the default palette instead of stopping.
	if err := loadTheme(); err != nil && (len(args) == 0 || args[0] != "theme") {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	cmd, rest := args[0], args[1:]
	if !autoRun(cmd, rest) {
		noteUse(useName(cmd, rest))
	}
	if cmd == "fakeagent" {
		if code := fake.Main(rest, os.Stdin, os.Stdout, os.Stderr); code != 0 {
			os.Exit(code)
		}
		return nil
	}
	if h := statelessCmds[cmd]; h != nil {
		return h(rest)
	}
	if h := extCmds[cmd]; h != nil {
		return h(rest)
	}
	if cmd == "changes" {
		return cmdChanges(rest)
	}
	f, err := openFleet()
	if err != nil {
		return err
	}
	name := commandName(cmd)
	if err := leaderScope(f, name, rest); err != nil {
		return err
	}
	if err := extBefore(f.Home, name); err != nil {
		return err
	}
	if name == "admiral" { // also "supervisor", the deprecated alias (ADR-26)
		return cmdAdmiral(f, cmd, rest)
	}
	if h := fleetCmds[name]; h != nil {
		return h(f, rest)
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

// statelessCmds need no fleet state or tmux; run tries them before it opens
// the fleet.
var statelessCmds = map[string]func(args []string) error{
	"keys":      cmdKeys,
	"playbook":  cmdPlaybook,
	"rule":      cmdRule,
	"touching":  cmdTouching,
	"lease":     cmdLease,
	"exec":      cmdExec,
	"adr":       cmdADR,
	"clara":     cmdClara,
	"design":    cmdDesign,
	"page":      cmdPage,
	"stats":     cmdStats,
	"estimate":  cmdEstimate,
	"retro":     cmdRetro,
	"merge":     cmdMerge,
	"graph":     cmdGraph,
	"acp-host":  cmdACPHost,
	"kagent":    cmdKagent,
	"version":   cmdVersion,
	"--version": cmdVersion,
	"logo":      cmdLogo,
	"theme":     cmdTheme,
	"doctor":    cmdDoctor,
	"present":   cmdPresent,
	// clip-clean is run by tmux's copy-command on each selection (ADR-28).
	"clip-clean": cmdClipClean,
	// browser-guard is run by the browser shims on an agent's PATH (ADR-200).
	"browser-guard": cmdBrowserGuard,
	// rm-guard is run by the rm shim on an agent's PATH for a recursive rm (ADR-334).
	"rm-guard": cmdRmGuard,
	// keyring-wait starts a copilot pane once the keyring is unlocked (ADR-347).
	"keyring-wait": cmdKeyringWait,
}

// fleetCmds run on an open fleet, keyed by commandName.
var fleetCmds = map[string]func(f *fleet.Fleet, args []string) error{
	"spawn":      cmdSpawn,
	"run":        cmdRun,
	"recall":     cmdRecall,
	"perf":       cmdPerf,
	"trix":       cmdTrix,
	"bag-o-trix": cmdTrix,
	"day":        cmdDay,
	"away":       cmdAway,
	"burst":      cmdBurst,
	"capture":    cmdCapture,
	"adopt":      cmdAdopt,
	"sessions":   cmdSessions,
	"ls":         cmdLs,
	"queue":      cmdQueue,
	"spend":      cmdSpend,
	"burn":       cmdBurn,
	"schedule":   cmdSchedule,
	"autostart":  cmdAutostart,
	"rounds":     cmdRounds,
	"harness":    cmdHarness,
	"worktrees":  cmdWorktrees,
	"branches":   cmdBranches,
	"info":       cmdInfo,
	"send":       cmdSend,
	"deck":       cmdDeck,
	"peek":       cmdPeek,
	"close":      cmdClose,
	"kill":       cmdClose, // hidden alias
	"park":       cmdPark,
	"wake":       cmdWake,
	"takeover":   cmdTakeover,
	"team":       cmdTeam,
	"mcp":        cmdMCP,
	"connect":    cmdConnect,
	"mail":       cmdMail,
	"access":     cmdAccess,
	"report":     cmdReport,
	"reports":    cmdReports,
	"wait":       cmdWait,
	"models":     cmdModels,
	"config":     cmdConfig,
	"profiles":   cmdProfiles,
	"note":       cmdNote,
	"prune":      cmdPrune,
	"ui":         cmdUI,
	"up":         cmdUp,
	"wall":       cmdWall,
	"snap":       cmdSnap,
	"watch":      cmdWatch,
	"update":     cmdUpdate,
	"hook":       cmdHook,
	"web":        cmdWeb,
	"canvas":     cmdCanvas,
	"help":       cmdHelp,
	"-h":         cmdHelp,
	"--help":     cmdHelp,
}

func cmdHelp(*fleet.Fleet, []string) error {
	fmt.Println(usage)
	return nil
}

// printJSON writes v indented, the shape every --json flag prints.
func printJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	return nil
}

// parseInterleaved parses flags that may come before, between or after positionals.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

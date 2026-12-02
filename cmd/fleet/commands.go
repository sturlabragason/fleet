package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fake"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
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
	if cmd != "away" || !slices.Contains(rest, "--seen") { // the pane-focus hook, not the user
		noteUse(commandName(cmd))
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
	"exec":      cmdExec,
	"adr":       cmdADR,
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
	"ui":         func(f *fleet.Fleet, _ []string) error { return cmdUI(f) },
	"up":         cmdUp,
	"wall":       cmdWall,
	"snap":       cmdSnap,
	"watch":      cmdWatch,
	"update":     cmdUpdate,
	"hook":       cmdHook,
	"web":        cmdWeb,
	"help":       cmdHelp,
	"-h":         cmdHelp,
	"--help":     cmdHelp,
}

func cmdHelp(*fleet.Fleet, []string) error {
	fmt.Println(usage)
	return nil
}

func cmdInfo(f *fleet.Fleet, rest []string) error {
	asJSON := len(rest) > 0 && rest[0] == "--json"
	if asJSON {
		rest = rest[1:]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet info [--json] <name>")
	}
	out, err := f.Info(rest[0])
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(os.Stdout, infoFields(out))
	}
	fmt.Println(out)
	return nil
}

// infoKey matches the start of one fleet info field; any other line (the
// queue's indented items) continues the field before it.
var infoKey = regexp.MustCompile(`^[a-z][a-z0-9 _-]*:`)

// infoFields turns fleet info's "key: value" lines into an object, the key
// in snake case ("git ahead of main" -> git_ahead_of_main).
func infoFields(out string) map[string]string {
	m := map[string]string{}
	last := ""
	for line := range strings.SplitSeq(out, "\n") {
		if !infoKey.MatchString(line) {
			if last != "" {
				m[last] += "\n" + line
			}
			continue
		}
		k, v, _ := strings.Cut(line, ":")
		last = strings.ReplaceAll(k, " ", "_")
		m[last] = strings.TrimSpace(v)
	}
	return m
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

func cmdSend(f *fleet.Fleet, rest []string) error {
	flags := map[string]bool{}
	for len(rest) > 0 && slices.Contains([]string{"--force", "--resume", "--now", "--queue"}, rest[0]) {
		flags[rest[0]] = true
		rest = rest[1:]
	}
	force, resume, now, queue := flags["--force"], flags["--resume"], flags["--now"], flags["--queue"]
	if now && len(rest) == 1 && !queue { // flush the held prompts only
		return f.SendNow(rest[0], "")
	}
	if len(rest) < 2 || (now && queue) {
		return fmt.Errorf("%s", sendUsage)
	}
	text := strings.Join(rest[1:], " ")
	if err := f.ClosedError(rest[0], "use fleet send --resume"); err != nil {
		if !resume {
			return err
		}
		_, held, err := f.Resume(rest[0], text)
		if err != nil {
			return err
		}
		if held {
			fmt.Println("resumed " + rest[0] + ": " + fleet.HeldNote(rest[0]))
		}
		return nil
	}
	if r, code := f.SendBlock(rest[0], true); r != "" && !force {
		f.Intervene(rest[0], board.KindSendRefused, code)
		return fmt.Errorf("not sent: %s; fleet send --force types it anyway", r)
	}
	d, err := f.Deliver(rest[0], text, now, queue)
	if err != nil || now {
		return err
	}
	fmt.Println(fleet.DeliveryNote(rest[0], d))
	return nil
}

const sendUsage = `usage: fleet send [--force] [--resume] [--now|--queue] <name> "text"`

func cmdClose(f *fleet.Fleet, rest []string) error {
	squad := false
	if n := len(rest); n > 0 && rest[n-1] == "--squad" {
		squad, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet close <name> [--squad]")
	}
	if squad {
		bad := 0
		for _, r := range f.SquadCloseAll(rest[0]) {
			if r.OK {
				n := ""
				if r.Note != "" {
					n = ". " + r.Note
				}
				fmt.Println("closed " + r.Agent + n)
				continue
			}
			bad++
			fmt.Fprintln(os.Stderr, r.Agent+": "+r.Note)
		}
		if bad > 0 {
			return fmt.Errorf("%d squad agent(s) not closed", bad)
		}
	} else if note := fleet.SquadNote(rest[0], f.Squad(rest[0])); note != "" {
		fmt.Println(note)
	}
	return f.Close(rest[0])
}

func cmdPark(f *fleet.Fleet, rest []string) error {
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet park <name>")
	}
	if err := f.Park(rest[0], ""); err != nil {
		return err
	}
	fmt.Printf("parked %s · fleet wake %s resumes it\n", rest[0], rest[0])
	return nil
}

func cmdWake(f *fleet.Fleet, rest []string) error {
	force := false
	if n := len(rest); n > 0 && rest[n-1] == "--force" {
		force, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet wake <name> [--force]")
	}
	ag, err := f.Wake(rest[0], force)
	if err != nil {
		return err
	}
	fmt.Printf("woke %s (%s) session %s in %s pane %s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID)
	return nil
}

func cmdProfiles(f *fleet.Fleet, args []string) error {
	if len(args) > 0 && args[0] == "registry" {
		return cmdProfilesRegistry(f, args[1:])
	}
	for _, n := range tools.Names(f.Profiles) {
		p := f.Profiles[n]
		argv, _ := p.Argv(tools.Vars{Fleet: "fleet", Name: "<name>", ID: "<id>", PeerMCP: "<peer-mcp>", PeerMCPClaude: "<peer-mcp>"}, tools.Launch{})
		fmt.Printf("%-16s %s  (patterns=%s can=%s)\n", n, strings.Join(argv, " "), p.Patterns, strings.Join(p.Caps(), ","))
	}
	fmt.Printf("\nprofiles: built-in + %s + [profile.*] in %s\n", tools.Path(f.Home), prefs.Path())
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

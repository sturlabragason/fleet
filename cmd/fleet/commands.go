package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fake"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/team"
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

func cmdSpawn(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
	isFake := fs.Bool("fake", false, "use the fake agent profile")
	wt := fs.Bool("worktree", false, "give the agent its own git worktree, whatever config.toml says")
	noWT := fs.Bool("no-worktree", false, "spawn straight into dir, with no worktree of its own")
	goal := fs.String("goal", "", "task card: the goal in one line")
	check := fs.String("check", "", "task card: done-check command, run in the agent's dir when it reports done (default: done_check, else merge_check, in the repo's .fleet/repo.toml; \"none\" for no check)")
	checkExit := fs.Int("check-exit", 0, "task card: exit code the done-check must return")
	result := fs.String("result", "", "task card: result file the agent writes, relative to its dir (default "+fleet.DefaultResult+", or result-<name>.md without a worktree of its own; result.md given explicitly is renamed the same way)")
	leader := fs.Bool("leader", false, "make it a leader: it may spawn a squad of its own and its agents report to it")
	interactive := fs.Bool("interactive", false, "the user talks to it directly: never auto-closed, reports progress until the user ends the session")
	effort := fs.String("effort", "", "worker playbook level: light, standard or pro (default: pro with a worktree, light without)")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default: driver in config.toml, else tmux)")
	model := fs.String("model", "", "model the agent runs: any id the profile's tool offers (fleet models <profile>; default: the profile's)")
	owner := fs.String("admiral", "", "admiral that owns the agent and gets its reports (default main)")
	first := fs.Bool("first", false, "if it has to queue, queue it at the top (--position top)")
	position := fs.String("position", "", "its place if it has to queue: "+fleet.QueuePlaces)
	route := fs.String("route", "", "fill dir, profile, effort, model, check, worktree, may, interactive and the prompt template from this route in routes.toml (flags win); args are then <name> [\"task\"]")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *owner != "" && *owner != supervisor.Main && !supervisor.Exists(f.Home, *owner) {
		return fmt.Errorf("no admiral %q (fleet admiral ls)", *owner)
	}
	var o fleet.SpawnOpts
	o.Role = fleet.Role{Leader: *leader, Interactive: *interactive, Admiral: *owner}
	o.Effort = *effort
	o.Driver = *driver
	o.Model = *model
	o.Place = *position
	if *first && o.Place == "" {
		o.Place = "top"
	}
	o.Card = fleet.NormalizeCard(&board.Card{Goal: *goal, Check: *check, Want: *checkExit, Result: *result})
	var set []string
	var interactiveSet *bool
	// Read which flag was passed, not just its value, so --worktree=false and
	// --no-worktree=false mean what they say.
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "worktree":
			set, o.Worktree = append(set, fl.Name), wt
		case "no-worktree":
			v := !*noWT
			set, o.Worktree = append(set, fl.Name), &v
		case "interactive":
			interactiveSet = interactive
		}
	})
	if len(set) > 1 {
		return fmt.Errorf("--worktree and --no-worktree are opposites; pass one")
	}
	a := fs.Args()
	var name, profile, dir, prompt string
	if *route != "" {
		if *isFake {
			return fmt.Errorf("--route and --fake don't mix: the route names the profile")
		}
		var err error
		if name, profile, dir, prompt, err = spawnRoute(f, *route, a, &o, interactiveSet); err != nil {
			return err
		}
	} else if *isFake {
		if len(a) < 1 {
			return fmt.Errorf("usage: fleet spawn --fake <name> [dir]")
		}
		name, profile = a[0], "fake"
		if len(a) > 1 {
			dir = a[1]
		}
	} else {
		if len(a) < 2 {
			return fmt.Errorf("usage: fleet spawn <name> <profile> [dir] [\"prompt\"]")
		}
		name, profile = a[0], a[1]
		if len(a) > 2 {
			dir = a[2]
		}
		if len(a) > 3 {
			prompt = strings.Join(a[3:], " ")
		}
	}
	// A leader that reaches for the CLI instead of fleet_squad_spawn used to
	// get a sibling: not in its squad, not in its team, reporting to the
	// admiral. Give it the squad member it meant (ADR-58).
	spawn := f.SpawnWith
	squadNote := ""
	me := f.Whoami("")
	if a, ok := f.Store.Load().Agents[me]; ok && me != "" && a.LeadBy != "" && *leader {
		// A top-level leader started from inside a squad would step
		// around max_depth (ADR-59).
		return fmt.Errorf("you are in %s's squad; your agents may not lead squads. Report to your leader instead", a.LeadBy)
	}
	if me != "" && f.IsLeader(me) {
		if *leader {
			return fmt.Errorf("you lead a squad; your agents may not lead squads of their own. Spawn with the fleet_squad_spawn tool")
		}
		spawn = func(o fleet.SpawnOpts, name, profile, dir, prompt string) (*board.Agent, error) {
			return f.SquadSpawn(me, o, name, profile, dir, prompt)
		}
		squadNote = "in your squad: it reports to you, not to the admiral. Spawn with the fleet_squad_spawn tool, not the CLI\n"
	}
	ag, err := spawn(o, name, profile, dir, prompt)
	if err != nil {
		return err
	}
	if ag.Status == string(status.Queued) {
		sp := f.Spot(ag.Name)
		fmt.Printf("queued %s (%s): %d ahead of it, %d busy, %s %d\n", ag.Name, f.SpawnLabel(ag), sp.Ahead, sp.Busy, sp.Key, sp.Limit)
		if ag.LastLine != "" {
			fmt.Println(ag.LastLine)
		}
		return nil
	}
	fmt.Printf("spawned %s (%s) in %s pane %s%s\n", ag.Name, f.SpawnLabel(ag), ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	fmt.Print(squadNote)
	if w := ag.Worktree; w != nil {
		fmt.Printf("worktree %s on branch %s (of %s)\n", w.Path, w.Branch, w.Repo)
	}
	if ag.Leader {
		fmt.Printf("leader: it has squad tools, and its agents' reports go to it\n")
	}
	if c := ag.Card; c != nil {
		fmt.Printf("task card: result file %s\n", c.Result)
		if c.Check != "" {
			fmt.Printf("done-check on report done: %s (want exit %d)\n", c.Check, c.Want)
		}
	}
	return nil
}

// leaderScope keeps the CLI run from inside a leader's pane to that
// leader's own squad, the same scope its fleet_squad_* tools have: it may
// close, send to, park and wake its members and nobody else, and it may not
// type into a member's prompt (ADR-53, ADR-59). Outside an agent pane, or
// in a plain agent's, nothing changes.
func leaderScope(f *fleet.Fleet, cmd string, rest []string) error {
	switch cmd {
	case "close", "kill", "send", "park", "wake", "takeover":
	default:
		return nil
	}
	me := f.Whoami("")
	if me == "" || !f.IsLeader(me) {
		return nil
	}
	// The target is the first non-flag argument: none of these commands
	// has a flag that takes a value. One that does must be skipped here.
	target := ""
	for _, a := range rest {
		if !strings.HasPrefix(a, "-") {
			target = a
			break
		}
	}
	if target == "" {
		return nil // the command's own usage error says what is missing
	}
	m, err := f.SquadMember(me, target)
	if err != nil {
		return fmt.Errorf("you lead a squad, so fleet %s acts only on your own agents: %w", cmd, err)
	}
	if cmd == "send" && m.Status == string(status.Waiting) {
		return fmt.Errorf("%s is on a prompt; report it to the admiral, you may not answer prompts", target)
	}
	return nil
}

func cmdAdopt(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	name := fs.String("name", "", "agent name (default: base name of dir)")
	dir := fs.String("dir", "", "working dir (default: the session's)")
	force := fs.Bool("force", false, "skip the session-exists and in-use checks")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default as for spawn)")
	a, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(a) == 0 {
		return fmt.Errorf("usage: fleet adopt [--name N] [--dir D] [--force] [--driver tmux|acp] [profile] <id | words...>")
	}
	ag, err := f.AdoptArgs(fleet.AdoptOpts{Name: *name, Dir: *dir, Force: *force, Driver: *driver}, a)
	if err != nil {
		return err
	}
	fmt.Printf("adopted %s (%s) session %s in %s pane %s%s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	return nil
}

func cmdSessions(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	all := fs.Bool("all", false, "include sessions with no prompt and ones on the board")
	asJSON := fs.Bool("json", false, "JSON output")
	n := fs.Int("n", 20, "max sessions (0 = all)")
	words, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	ss, err := f.Sessions(sessions.Opts{Words: words, All: *all, Limit: *n})
	if err != nil {
		return err
	}
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		if ss == nil {
			ss = []sessions.Session{}
		}
		return e.Encode(ss)
	}
	home, _ := os.UserHomeDir()
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "AGE\tPROFILE\tDIR\tTITLE\tID\tFLAGS")
	for _, s := range ss {
		d := s.Dir
		if home != "" && (d == home || strings.HasPrefix(d, home+"/")) {
			d = "~" + d[len(home):]
		}
		if r := []rune(d); len(r) > 40 {
			d = "…" + string(r[len(r)-39:])
		}
		var flags []string
		if s.InUse {
			flags = append(flags, "in use")
		}
		if s.OnBoard {
			flags = append(flags, "on board")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", sessions.Age(time.Since(s.Updated)), s.Profile, d, sessions.OneLine(s.Title, 60), sessions.Short(s.ID), strings.Join(flags, ", "))
	}
	return w.Flush()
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

func cmdLs(f *fleet.Fleet, args []string) error {
	// `fleet ls` drains the queue and runs the memory guard too, so neither
	// waits for the overview TUI (§7, §7a). The launch runs in this
	// process: a goroutine would die with it.
	f.DrainQueue, f.DrainSync = true, true
	as, err := f.Refresh()
	if err != nil {
		return err
	}
	return writeLs(os.Stdout, as, f.Teams.ByAgent(), len(args) > 0 && args[0] == "--json")
}

// lsAgent adds the schema and team fields to the JSON of an agent without
// touching board.Agent. `fleet ls --json` stays a bare array, which scripts
// already parse, so the schema number (ADR-126) rides on each element.
type lsAgent struct {
	*board.Agent
	Team      string `json:"team,omitempty"`
	TeamColor string `json:"team_color,omitempty"`
}

// MarshalJSON splices the extra fields onto the agent's own JSON. board.Agent
// marshals itself (ADR-58), and an embedded type's marshaller would otherwise
// be promoted and swallow them.
func (l lsAgent) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(l.Agent)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return b, nil
	}
	var extra []byte
	where := ""
	if l.Where == "" {
		where = l.WhereName() // "local"; a remote agent's own "where" is already in b (ADR-150)
	}
	for _, kv := range [][2]string{{"team", l.Team}, {"team_color", l.TeamColor}, {"where", where}} {
		if kv[1] == "" {
			continue
		}
		v, err := json.Marshal(kv[1])
		if err != nil {
			return nil, err
		}
		extra = append(append(extra, `,"`+kv[0]+`":`...), v...)
	}
	out := fmt.Appendf(nil, `{"schema":%d`, board.Schema)
	if len(b) > 2 {
		out = append(append(out, ','), b[1:len(b)-1]...)
	}
	return append(append(out, extra...), '}'), nil
}

// writeLs prints the agent table. The TEAM column appears only when a listed
// agent has a team, so the output without teams is unchanged.
func writeLs(out io.Writer, as []*board.Agent, teams map[string]team.Info, asJSON bool) error {
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		ls := make([]lsAgent, len(as))
		for i, a := range as {
			ls[i] = lsAgent{Agent: a, Team: teams[a.Name].Team, TeamColor: teams[a.Name].Color}
		}
		return e.Encode(ls)
	}
	withTeam, withWhere := false, false
	for _, a := range as {
		if teams[a.Name].Team != "" {
			withTeam = true
		}
		if a.Where != "" {
			withWhere = true
		}
	}
	where := func(a *board.Agent) string { return "" }
	if withWhere {
		where = func(a *board.Agent) string { return "\t" + a.WhereName() }
	}
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	if withTeam {
		fmt.Fprint(w, "NAME\tTEAM\tPROFILE\tDRIVER")
	} else {
		fmt.Fprint(w, "NAME\tPROFILE\tDRIVER")
	}
	if withWhere {
		fmt.Fprint(w, "\tWHERE")
	}
	fmt.Fprintln(w, "\tSTATUS\tFOR\tPANE\tLAST LINE")
	colors := []string{""}
	for _, a := range as {
		ll := a.LastLine
		if len(ll) > 60 {
			ll = ll[:60]
		}
		name := a.Name
		if withTeam {
			ti := teams[a.Name]
			cell := ""
			if ti.Team != "" {
				cell = teamMark + " " + ti.Team
			}
			name += "\t" + cell
			colors = append(colors, ti.Color)
		}
		fmt.Fprintf(w, "%s\t%s\t%s%s\t%s\t%s\t%s\t%s\n", name, a.Profile, a.DriverName(), where(a), a.Status, time.Since(a.StatusSince).Round(time.Second), a.PaneID, ll)
	}
	w.Flush()
	table := buf.String()
	if withTeam {
		table = colourMarks(table, strings.Index(table, "TEAM"), colors)
	}
	return printColoured(out, table)
}

func cmdPeek(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("peek", flag.ContinueOnError)
	fs.Bool("raw", true, "raw pane text (summaries come in slice 7)")
	n := fs.Int("n", 0, "lines of history")
	live := fs.Bool("live", false, "live colour view of the pane (the preview popup)")
	sum := fs.Bool("summary", false, "about 5 lines from a cheap model instead of the pane text")
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if name == "" && fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	if name == "" {
		return fmt.Errorf("usage: fleet peek <name> [--raw] [-n N] | fleet peek --live <name> | fleet peek --summary <name>")
	}
	if *live {
		return cmdPeekLive(f, name)
	}
	if *sum {
		return cmdPeekSummary(f, name)
	}
	out, err := f.Peek(name, *n)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

// dirNote tells the user when fleet did not start the agent where it was
// asked to: a home-directory spawn goes to a scratch dir of its own (ADR-47).
func dirNote(f *fleet.Fleet, dir string) string {
	if !f.InScratch(dir) {
		return ""
	}
	return "\n  " + fleet.RedirectNote()
}

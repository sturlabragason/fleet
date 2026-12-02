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

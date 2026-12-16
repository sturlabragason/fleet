package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/park"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/proc"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/watch"
)

// minTmux is the oldest tmux fleet runs on: display-popup -b/-T (the
// changes, keys and peek popups) came in tmux 3.3.
var minTmux = [2]int{3, 3}

const (
	levelOK   = "ok"
	levelWarn = "warn"
	levelFail = "fail"
	levelInfo = "info"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// doctorEnv is what fleet doctor reads from the machine, so tests can replace it.
type doctorEnv struct {
	home, userHome, exe string
	getenv              func(string) string
	tmuxVersion         func() (string, error)
	look                func(cmd string) error         // nil: as spawn looks (fleet.CheckCommand)
	orphans             func() ([]fleet.Orphan, error) // nil: not checked
	companions          func() []companion.Status      // nil: not checked
	schedules           bool                           // check scheduled routes' timers (ADR-211)
	remote              func() string                  // main admiral's Remote Control link; nil: not read (ADR-309)
	cassHealth          func() string                  // what is wrong with the cass index, "" when fine; nil: not checked
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errors.New("usage: fleet doctor [--json]")
	}
	userHome, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	env := doctorEnv{home: logx.Home(), userHome: userHome, exe: exe, getenv: os.Getenv, tmuxVersion: tmuxVersion}
	env.orphans = func() ([]fleet.Orphan, error) {
		f, err := fleet.Open()
		if err != nil {
			return nil, err
		}
		return f.Orphans()
	}
	env.companions = func() []companion.Status {
		var out []companion.Status
		for _, s := range companion.Registered() {
			out = append(out, companion.Check(s))
		}
		return out
	}
	env.schedules = true
	env.cassHealth = cassHealthNow
	env.remote = func() string {
		f, err := fleet.Open()
		if err != nil {
			return ""
		}
		return f.AdmiralRemote(supervisor.Main)
	}
	return writeDoctor(os.Stdout, doctor(env), *asJSON)
}

// tmuxVersion runs `tmux -V`, which prints the version without starting a server.
func tmuxVersion() (string, error) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return "", err
	}
	out, err := exec.CommandContext(context.Background(), "tmux", "-V").Output()
	return strings.TrimSpace(string(out)), err
}

func writeDoctor(w io.Writer, cs []doctorCheck, asJSON bool) error {
	if asJSON {
		b, err := json.MarshalIndent(cs, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(b))
	} else {
		for _, c := range cs {
			line := fmt.Sprintf("%-4s  %s: %s", c.Level, c.Name, c.Detail)
			if c.Fix != "" {
				line += " · fix: " + c.Fix
			}
			fmt.Fprintln(w, line)
		}
	}
	if slices.ContainsFunc(cs, func(c doctorCheck) bool { return c.Level == levelFail }) {
		return exitCode(1)
	}
	return nil
}

func doctor(env doctorEnv) []doctorCheck {
	cs := []doctorCheck{checkTmux(env.tmuxVersion), checkLocale(env.getenv), checkLocalBin(env), checkBoard(env), checkWatcher(env.home, time.Now())}
	if env.orphans != nil {
		cs = append(cs, checkOrphans(env.orphans))
	}
	pr, c := checkConfig(env)
	cs = append(cs, c)
	userTools, profiles, c := checkTools(env, pr)
	cs = append(cs, c)
	if profiles == nil {
		cs = append(cs, doctorCheck{Name: "profiles", Level: levelWarn, Detail: "not checked: tools.toml does not load"})
	} else {
		cs = append(cs, checkProfiles(env, pr, userTools, profiles)...)
		if c, ok := checkRemote(env, pr, profiles); ok {
			cs = append(cs, c)
		}
		if c, ok := checkGuard(env.home, env.userHome, profiles); ok {
			cs = append(cs, c)
		}
	}
	if env.companions != nil {
		cs = append(cs, checkCompanions(env.companions())...)
	}
	if c, ok := checkCass(env.cassHealth); ok {
		cs = append(cs, c)
	}
	if c, ok := checkDesktop(env.userHome, env.getenv); ok && env.userHome != "" {
		cs = append(cs, c)
	}
	now := time.Now()
	if c, ok := checkGraphs(graph.List(env.home), graph.Reads(env.home, now.Add(-graphReadsWindow)), mapRefusals(env.home, now.Add(-graphReadsWindow)), env.userHome, now); ok {
		cs = append(cs, c)
	}
	if c, ok := checkThemes(env, prefs.ThemeDir()); ok {
		cs = append(cs, c)
	}
	if c, ok := checkEstimates(env.home); ok {
		cs = append(cs, c)
	}
	if c, ok := checkRules(env.home); ok {
		cs = append(cs, c)
	}
	if c, ok := checkFeatures(env.home); ok {
		cs = append(cs, c)
	}
	if env.schedules {
		if c, ok := checkSchedules(context.Background(), env.home); ok {
			cs = append(cs, c)
		}
	}
	look := env.look
	if look == nil {
		look = func(cmd string) error { _, err := exec.LookPath(cmd); return err }
	}
	if c, ok := checkRTK(env.userHome, look); ok {
		cs = append(cs, c)
	}
	return cs
}

// checkCompanions is the "optional tools" block (ADR-126): one line per
// companion CLI, ok or info, never a failure. A missing one names the
// feature that is off and how to get it; fleet never installs it.
func checkCompanions(sts []companion.Status) []doctorCheck {
	var cs []doctorCheck
	for _, st := range sts {
		c := doctorCheck{Name: "optional: " + st.Spec.Name, Level: levelOK}
		var e *companion.Error
		switch {
		case st.Err == nil:
			c.Detail = st.Path
			if st.Version != "" {
				c.Detail += " " + st.Version
			}
			if st.Source != "PATH" {
				c.Detail += " (from " + st.Source + ")"
			}
		case errors.As(st.Err, &e) && errors.Is(e.Err, companion.ErrOff):
			c.Level, c.Detail = levelInfo, "off by "+st.Source+": "+st.Spec.Feature+" is off"
		default:
			c.Level, c.Detail, c.Fix = levelInfo, st.Err.Error()+": "+st.Spec.Feature+" is off", st.Spec.Hint
		}
		cs = append(cs, c)
	}
	return cs
}

// graphReadsWindow is how far back doctor counts graph reads (ADR-165).
const graphReadsWindow = 7 * 24 * time.Hour

// checkGraphs lists the code graphs fleet keeps (DESIGN §6.15) with their
// age, the graph reads of the last week by use (ADR-165) and the dones the
// code-map gate refused in it (ADR-282); ok is false when there are none.
func checkGraphs(sts []graph.Stamp, reads map[string]int, refused int, userHome string, now time.Time) (doctorCheck, bool) {
	if len(sts) == 0 {
		return doctorCheck{}, false
	}
	var parts []string
	for _, st := range sts {
		root := st.Root
		if userHome != "" {
			if rel, ok := strings.CutPrefix(root, userHome+"/"); ok {
				root = "~/" + rel
			}
		}
		parts = append(parts, fmt.Sprintf("%s %s old", root, now.Sub(st.BuiltAt).Round(time.Minute)))
	}
	sort.Strings(parts)
	detail := strings.Join(parts, ", ")
	uses, total := make([]string, 0, len(reads)), 0
	for u, n := range reads {
		uses = append(uses, fmt.Sprintf("%s %d", u, n))
		total += n
	}
	sort.Strings(uses)
	detail += fmt.Sprintf("; %d reads in 7 days", total)
	if total > 0 {
		detail += " (" + strings.Join(uses, ", ") + ")"
	}
	detail += fmt.Sprintf("; %d done(s) refused for no code-map read in 7 days", refused)
	return doctorCheck{Name: "code graphs", Level: levelInfo, Detail: detail}, true
}

// mapRefusals counts the dones the code-map gate sent back since t
// (done_refused events with code no_map_read, ADR-282); 0 when the event
// log can't be read.
func mapRefusals(home string, since time.Time) int {
	evs, err := board.NewStore(home).ReadEvents(since)
	if err != nil {
		return 0 // doctor's line is a measure; a broken log shows on the board check
	}
	n := 0
	for _, e := range evs {
		if e.Kind == board.KindDoneRefused && e.Detail == board.RefusedNoMapRead {
			n++
		}
	}
	return n
}

var tmuxVersionRe = regexp.MustCompile(`^tmux (?:next-)?(\d+)\.(\d+)`)

func checkTmux(version func() (string, error)) doctorCheck {
	need := fmt.Sprintf("%d.%d", minTmux[0], minTmux[1])
	c := doctorCheck{Name: "tmux"}
	v, err := version()
	if err != nil || v == "" {
		c.Level, c.Detail, c.Fix = levelFail, "not found on PATH", "install tmux "+need+" or newer"
		return c
	}
	m := tmuxVersionRe.FindStringSubmatch(v)
	if m == nil {
		c.Level, c.Detail = levelWarn, fmt.Sprintf("%q: can't read the version; fleet needs %s or newer", v, need)
		return c
	}
	maj, _ := strconv.Atoi(m[1])
	mnr, _ := strconv.Atoi(m[2])
	if maj < minTmux[0] || maj == minTmux[0] && mnr < minTmux[1] {
		c.Level, c.Detail, c.Fix = levelFail, fmt.Sprintf("%s is too old; fleet needs %s or newer", v, need), "upgrade tmux"
		return c
	}
	c.Level, c.Detail = levelOK, fmt.Sprintf("%s (fleet needs %s or newer)", v, need)
	return c
}

// checkLocale warns only: fleet runs tmux with -u (#21), but the agents'
// panes inherit the locale, and a tool may draw its screen in ASCII under it.
func checkLocale(getenv func(string) string) doctorCheck {
	c := doctorCheck{Name: "locale"}
	name, val := logo.Locale(getenv)
	if logo.UTF8(val) {
		c.Level, c.Detail = levelOK, name+"="+val
		return c
	}
	if val == "" {
		val = "(unset)"
	}
	c.Level = levelWarn
	c.Detail = name + "=" + val + " is not UTF-8; fleet forces tmux to UTF-8, but the agents' panes inherit this"
	c.Fix = "export " + name + "=C.UTF-8 in your shell profile"
	return c
}

func checkLocalBin(env doctorEnv) doctorCheck {
	dir := filepath.Join(env.userHome, ".local", "bin")
	c := doctorCheck{Name: "PATH"}
	if slices.ContainsFunc(filepath.SplitList(env.getenv("PATH")), func(d string) bool { return d != "" && filepath.Clean(d) == dir }) {
		c.Level, c.Detail = levelOK, "~/.local/bin is on PATH"
		return c
	}
	c.Level, c.Detail = levelWarn, "~/.local/bin is not on PATH; fleet and the agent CLIs installed there won't run from a shell"
	c.Fix = `export PATH="$HOME/.local/bin:$PATH" in your shell profile`
	return c
}

// tildePath shows a path under the user's home as ~/...
func tildePath(env doctorEnv, p string) string {
	if env.userHome != "" && strings.HasPrefix(p, env.userHome+string(filepath.Separator)) {
		return "~" + p[len(env.userHome):]
	}
	return p
}

// checkBoard fails when board.json or closed.json does not read: fleet
// refuses to write over it, so every spawn, close and refresh errors until
// the file is fixed or moved aside (ADR-113).
func checkBoard(env doctorEnv) doctorCheck {
	c := doctorCheck{Name: "board"}
	if err := board.NewStore(env.home).Check(); err != nil {
		c.Level, c.Detail, c.Fix = levelFail, err.Error(), "repair the file from its .broken copy, or move it aside to start empty"
		return c
	}
	c.Level, c.Detail = levelOK, "board.json and closed.json read"
	return c
}

// checkWatcher warns when a watcher left a heartbeat but is not keeping the
// board fresh: dead, hung, or every refresh failing or panicking (ADR-113).
// The overview refreshes for itself meanwhile, so it is a warning only.
func checkWatcher(home string, now time.Time) doctorCheck {
	c := doctorCheck{Name: "watcher"}
	b, ok := watch.ReadBeat(home)
	switch {
	case !ok:
		c.Level, c.Detail = levelOK, "none running (fleet up starts one)"
	case watch.Live(home, now):
		c.Level, c.Detail = levelOK, fmt.Sprintf("pid %d, last refresh %s ago", b.PID, now.Sub(b.OK).Round(time.Second))
	default:
		c.Level = levelWarn
		c.Detail = fmt.Sprintf("pid %d is not keeping the board fresh (heartbeat %s ago, last good refresh %s ago)", b.PID, now.Sub(b.At).Round(time.Second), now.Sub(b.OK).Round(time.Second))
		c.Fix = "see ~/.fleet/logs/fleet.log (component=watch); fleet up restarts it"
	}
	return c
}

// checkOrphans warns about agent processes that outlived their agent's
// pane (ADR-122, #48), with the documents a LibreOffice one holds (ADR-139).
// It only reports: the watcher reaps what is safe to reap.
func checkOrphans(list func() ([]fleet.Orphan, error)) doctorCheck {
	c := doctorCheck{Name: "orphans"}
	orph, err := list()
	switch {
	case errors.Is(err, fleet.ErrNoOwnerTags):
		c.Level, c.Detail = levelInfo, "not checked: "+err.Error()
	case err != nil:
		c.Level, c.Detail = levelWarn, "not checked: "+err.Error()
	case len(orph) == 0:
		c.Level, c.Detail = levelOK, "no agent processes outlived their pane"
	default:
		var mem uint64
		var ps, kill, office []string
		for _, o := range orph {
			mem += o.Mem
			left := ""
			switch {
			case o.GUI:
				left = ", a desktop app left alone"
			case o.Spared:
				left = ", a daemon left alone"
			}
			if len(o.Docs) > 0 {
				left += ", documents open: " + strings.Join(o.Docs, ", ")
			}
			ps = append(ps, fmt.Sprintf("%s pid %d (%s, %s%s)", o.Agent, o.PID, o.Comm, park.Bytes(o.Mem), left))
			switch {
			case proc.Office(o.Comm):
				office = append(office, strconv.Itoa(o.PID))
			case o.GUI: // the user's window: nothing to fix
			default:
				kill = append(kill, strconv.Itoa(o.PID))
			}
		}
		c.Level = levelWarn
		c.Detail = fmt.Sprintf("%d leftover agent process(es), %s: %s", len(orph), park.Bytes(mem), strings.Join(ps, "; "))
		var fix []string
		if len(kill) > 0 {
			fix = append(fix, "the watcher reaps non-daemons within a few minutes (fleet up starts it); or kill "+strings.Join(kill, " "))
		}
		if len(office) > 0 {
			fix = append(fix, "LibreOffice (pid "+strings.Join(office, ", ")+") runs every open document in one process: close the documents first, then quit it")
		}
		c.Fix = strings.Join(fix, "; ")
	}
	return c
}

func checkConfig(env doctorEnv) (*prefs.Prefs, doctorCheck) {
	path := prefs.Path()
	c := doctorCheck{Name: "config.toml"}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		c.Level, c.Detail = levelOK, "none at "+tildePath(env, path)+"; using defaults"
		return nil, c
	}
	pr, err := prefs.Load()
	if err != nil {
		c.Level, c.Detail, c.Fix = levelFail, err.Error(), "fix the file; see examples/config.toml.example"
		return nil, c
	}
	c.Level, c.Detail = levelOK, tildePath(env, path)+" parses"
	if w := pr.Stray(); w != "" {
		c.Level, c.Detail, c.Fix = levelWarn, w, "move it under its section; see examples/config.toml.example"
	}
	return pr, c
}

// checkTools returns the profile names ~/.fleet/tools.toml defines and the
// loaded profiles (nil when they don't load).
func checkTools(env doctorEnv, pr *prefs.Prefs) ([]string, map[string]tools.Profile, doctorCheck) {
	path := tools.Path(env.home)
	c := doctorCheck{Name: "tools.toml"}
	doc, err := conf.ParseFile(path)
	if err != nil {
		c.Level, c.Detail, c.Fix = levelFail, tildePath(env, path)+": "+err.Error(), "fix the file; fleet profiles shows what loads"
		return nil, nil, c
	}
	ps, err := tools.LoadWith(env.home, pr.ToolsDoc())
	if err != nil {
		c.Level, c.Detail, c.Fix = levelFail, err.Error(), "fix the file; fleet profiles shows what loads"
		return nil, nil, c
	}
	var names []string
	for n := range doc {
		if n != "" {
			names = append(names, n)
		}
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		c.Level, c.Detail = levelOK, "none at "+tildePath(env, path)+"; built-in profiles only"
	} else {
		c.Level, c.Detail = levelOK, tildePath(env, path)+" parses"
	}
	return names, ps, c
}

// checkProfiles checks the command of every profile the user defines (in
// tools.toml or a [profile.<name>] in config.toml) and of the admiral's
// profile, as a spawn (or, for the admiral, fleet up) would with
// fleet.CheckCommand (#23). The admiral's is a fail, since fleet up can't
// start without it; another is a warn.
func checkProfiles(env doctorEnv, pr *prefs.Prefs, userTools []string, ps map[string]tools.Profile) []doctorCheck {
	f := &fleet.Fleet{Home: env.home, Exe: env.exe, Profiles: ps, Prefs: pr, LookCmd: env.look}
	admiral, _, _ := resolveAdmiralProfile("", ps, env.getenv, supervisor.LoadChoiceOf(env.home, supervisor.Main), pr.AdmiralProfile())
	names := append([]string{admiral}, userTools...)
	for n := range pr.ToolsDoc() {
		names = append(names, n)
	}
	slices.Sort(names[1:])
	var cs []doctorCheck
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		c := doctorCheck{Name: "profile " + n}
		p, ok := ps[n]
		if !ok {
			// tools.LoadWith drops it: a local-only section with no command.
			c.Level, c.Detail = levelWarn, "config.toml [profile."+n+"] sets no command and is no tool profile, so fleet ignores it"
			c.Fix = "set its command, or fix the name (fleet profiles lists them)"
			cs = append(cs, c)
			continue
		}
		// The admiral always runs the tool's own screen (fleet up).
		driver, role := f.DefaultDriver(n), ""
		if n == admiral {
			driver, role = prefs.DriverTmux, ", the admiral's"
		}
		if err := f.CheckCommand(n, p, driver); err != nil {
			c.Level, c.Detail = levelWarn, err.Error()+" (driver "+driver+role+")"
			c.Fix = "install it, or set its command in tools.toml"
			if p.Install != "" {
				c.Fix = p.Install + " (fleet never installs it)"
			}
			if n == admiral {
				c.Level = levelFail
				c.Fix += ", or pick another admiral: fleet --admiral-profile NAME up"
			}
		} else {
			cmd := p.Command
			if driver == prefs.DriverACP && len(p.ACPCommand) > 0 {
				cmd = p.ACPCommand[0]
			}
			c.Level, c.Detail = levelOK, strings.ReplaceAll(cmd, "{fleet}", "fleet")+" found (driver "+driver+role+")"
		}
		cs = append(cs, c)
	}
	return cs
}

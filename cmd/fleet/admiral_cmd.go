package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

// Several admirals on one fleet (DESIGN §6.12, ADR-64): the `fleet admiral
// add|ls|close|give` verbs and the plumbing that starts their panes.

// AdmiralEnv carries a non-main admiral's name to its fleet MCP server, for
// profiles whose MCP config is a file (copilot's supervisor/.mcp.json).
const AdmiralEnv = "FLEET_ADMIRAL_NAME"

// admiralLabel is how messages name an admiral: "admiral" for main.
func admiralLabel(adm string) string {
	if adm == supervisor.Main || adm == "" {
		return "admiral"
	}
	return "admiral " + adm
}

// nameFlag takes `--name N` out of args. No flag means main; a name that is
// not an admiral of this fleet is an error.
func nameFlag(f *fleet.Fleet, args []string) (string, []string, error) {
	adm, rest := supervisor.Main, args[:0:0]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--name" && i+1 < len(args):
			adm = args[i+1]
			i++
		case strings.HasPrefix(a, "--name="):
			adm = strings.TrimPrefix(a, "--name=")
		default:
			rest = append(rest, a)
		}
	}
	if adm != supervisor.Main && !supervisor.Exists(f.Home, adm) {
		return "", nil, fmt.Errorf("no admiral %q (fleet admiral ls)", adm)
	}
	return adm, rest, nil
}

// newAdmiralPane starts the pane of a registered non-main admiral beside the
// main admiral and records its session.
func newAdmiralPane(f *fleet.Fleet, adm, prof string) (string, error) {
	sl, err := supervisorCmdOf(f, adm, prof, "")
	if err != nil {
		return "", err
	}
	pane, err := splitAdmiralPane(f, adm, sl)
	if err != nil {
		return "", err
	}
	if err := supervisor.SaveOf(f.Home, adm, supervisor.Session{SessionID: sl.ID, Profile: sl.Profile, PaneID: pane, Started: time.Now(), Dir: sl.Dir, Generation: 1, Driver: sl.Driver}); err != nil {
		logx.For("admiral").Error("save admiral session", "admiral", adm, "err", err)
	}
	return pane, nil
}

// splitAdmiralPane starts sl as admiral adm's pane under the admirals in
// main's window.
func splitAdmiralPane(f *fleet.Fleet, adm string, sl supLaunch) (string, error) {
	target := mainTarget()
	if p, err := supervisor.FindPane(f.T, target); err == nil {
		target = lastAdmiralWith(f, p)
	}
	a := []string{"split-window", "-d", "-v", "-t", target, "-P", "-F", "#{pane_id}", "-c", sl.Dir}
	for _, e := range sl.Env {
		a = append(a, "-e", e)
	}
	pane, err := f.T.Run(append(a, sl.Cmd)...)
	if err != nil {
		return "", err
	}
	setAdmiralPaneOptsOf(f, adm, pane, sl.Profile)
	logx.For("admiral").Info("admiral pane", "admiral", adm, "profile", sl.Profile, "pane", pane)
	return pane, nil
}

// lastAdmiralWith is the bottom admiral pane in main's window, so a new
// admiral stacks under every admiral already there (main's pane if alone).
func lastAdmiralWith(f *fleet.Fleet, mainPane string) string {
	win, err := f.T.Run("display-message", "-p", "-t", mainPane, "#{window_id}")
	if err != nil {
		return mainPane
	}
	panes, err := f.T.ListPanes(strings.TrimSpace(win))
	if err != nil {
		return mainPane
	}
	last := mainPane
	for _, p := range panes {
		if p.Role == "sup" && !p.Dead {
			last = p.ID
		}
	}
	return last
}

// ensureAdmirals gives every registered admiral a live pane (fleet up).
func ensureAdmirals(f *fleet.Fleet) {
	panes, _ := f.T.ListPanes("")
	have := map[string]bool{}
	for _, p := range panes {
		if p.Role == "sup" && p.Session == fleet.Session {
			have[p.Admiral] = true
		}
	}
	for _, a := range supervisor.Admirals(f.Home) {
		if have[a.Name] || a.External {
			continue
		}
		if sl, old, ok := rebootLaunch(f, a.Name, ""); ok {
			pane, err := splitAdmiralPane(f, a.Name, sl)
			if err == nil {
				settleRebootResume(f, a.Name, pane, old, sl)
				continue
			}
			logx.For("admiral").Error("resume admiral after reboot", "admiral", a.Name, "err", err)
		}
		if _, err := newAdmiralPane(f, a.Name, a.Profile); err != nil {
			logx.For("admiral").Error("start admiral", "admiral", a.Name, "err", err)
			fmt.Fprintf(os.Stderr, "fleet: admiral %s: %v\n", a.Name, err)
		}
	}
}

func cmdAdmiralAdd(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("admiral add", flag.ContinueOnError)
	prof := fs.String("profile", "", "tool profile (default: main's)")
	external := fs.Bool("external", false, "register a pane-less admiral for an MCP client outside tmux (ADR-159)")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() != 1 {
		return fmt.Errorf("usage: fleet admiral add NAME [--profile P | --external]")
	}
	name := fs.Arg(0)
	if *external {
		if _, err := supervisor.AddExternal(f.Home, name, f.Prefs.AdmiralMax()); err != nil {
			return err
		}
		fmt.Printf("admiral %s registered, external: serve it with fleet mcp --admiral %s\n", name, name)
		return nil
	}
	if !f.T.HasSession(fleet.Session) {
		return fmt.Errorf("fleet is not up; run fleet up")
	}
	if *prof == "" {
		*prof = resolveAdmiralOf(f, supervisor.Main)
	}
	if _, ok := f.Profiles[*prof]; !ok {
		return fmt.Errorf("no profile %q (have %s)", *prof, strings.Join(tools.Names(f.Profiles), ", "))
	}
	if _, err := supervisor.Add(f.Home, name, *prof, f.Prefs.AdmiralMax()); err != nil {
		return err
	}
	if _, err := newAdmiralPane(f, name, *prof); err != nil {
		if rerr := supervisor.Remove(f.Home, name); rerr != nil {
			logx.For("admiral").Warn("undo add", "admiral", name, "err", rerr)
		}
		return err
	}
	if err := wall.New(f.T, fleet.Session).Apply(); err != nil {
		logx.For("admiral").Error("apply", "err", err)
	}
	msg := fmt.Sprintf("admiral %s started on %s", name, *prof)
	display(f, msg)
	fmt.Println(msg)
	return nil
}

// reorderFlags moves flags before positionals so `add NAME --profile P` parses.
func reorderFlags(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			flags = append(flags, args[i])
			if !strings.Contains(args[i], "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, args[i])
		}
	}
	return append(flags, pos...)
}

func cmdAdmiralLs(f *fleet.Fleet, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return fmt.Errorf("usage: fleet admiral ls [--json]")
	}
	type row struct {
		Name    string `json:"name"`
		Profile string `json:"profile"`
		Pane    string `json:"pane"`
		Agents  int    `json:"agents"`
		Unread  int    `json:"unread"`
	}
	rows := []row{}
	by := f.UnreadBy()
	owned := map[string]int{}
	for _, a := range f.Store.Load().Agents {
		owned[a.Owner()]++
	}
	for _, n := range f.AdmiralNames() {
		prof := f.Prefs.AdmiralProfile()
		if s := supervisor.CurrentOf(f.Home, f.T, mainTarget(), n); s.Profile != "" {
			prof = s.Profile
		}
		pane, err := admiralPane(f, n)
		if err != nil {
			pane = "-"
		}
		if supervisor.IsExternal(f.Home, n) {
			prof, pane = "external", "-"
		}
		rows = append(rows, row{n, prof, pane, owned[n], by[n]})
	}
	if asJSON {
		return printJSON(os.Stdout, rows)
	}
	for _, r := range rows {
		fmt.Printf("%-16s %-18s %-5s %d agents · %d unread\n", r.Name, r.Profile, r.Pane, r.Agents, r.Unread)
	}
	return nil
}

// admiralPane is an admiral's pane, in the main window or, hidden, another.
func admiralPane(f *fleet.Fleet, name string) (string, error) {
	pane, err := supervisor.FindPaneOf(f.T, mainTarget(), name)
	if err != nil {
		panes, _ := f.T.ListPanes("")
		for _, p := range panes {
			if p.Role == "sup" && p.Admiral == name {
				return p.ID, nil
			}
		}
	}
	return pane, err
}

func cmdAdmiralClose(f *fleet.Fleet, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: fleet admiral close NAME")
	}
	name := args[0]
	pane, perr := admiralPane(f, name)
	agents, reports, err := f.CloseAdmiral(name)
	if err != nil {
		return err
	}
	if perr == nil {
		if err := f.KillPane(pane); err != nil {
			logx.For("admiral").Warn("kill admiral pane", "admiral", name, "pane", pane, "err", err)
		}
	}
	if err := wall.New(f.T, fleet.Session).Apply(); err != nil {
		logx.For("admiral").Error("apply", "err", err)
	}
	msg := fmt.Sprintf("admiral %s closed · %d agents and %d unread reports → main", name, agents, reports)
	display(f, msg)
	fmt.Println(msg)
	return nil
}

// cmdAdmiralMin: `fleet admiral min NAME` minimizes an admiral pane in the
// admiral column, or gives a minimized one an even share back (ADR-84).
func cmdAdmiralMin(f *fleet.Fleet, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: fleet admiral min NAME")
	}
	min, err := wall.New(f.T, fleet.Session).MinimizeAdmiral(args[0])
	if err != nil {
		return err
	}
	msg := "admiral " + args[0] + " restored"
	if min {
		msg = "admiral " + args[0] + " minimized · fleet admiral min " + args[0] + " restores"
	}
	display(f, msg)
	fmt.Println(msg)
	return nil
}

// cmdAdmiralGive: `fleet admiral give AGENT --to NAME` (the user's hand-over).
func cmdAdmiralGive(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("admiral give", flag.ContinueOnError)
	to := fs.String("to", "", "admiral that takes the agent")
	note := fs.String("note", "", "what the receiving admiral needs to know (an open ask for it)")
	menu := fs.Bool("menu", false, "the menu popup's side of the admiral picker (internal)")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() != 1 {
		return fmt.Errorf("usage: fleet admiral give AGENT [--to NAME] [--note TEXT]")
	}
	if *menu {
		return runMenu(ownerItems(f, fs.Arg(0)))
	}
	if *to == "" { // no target: ask in a menu (the overview's O and right-click)
		return ownerMenu(f, fs.Arg(0))
	}
	n, err := f.Give("", fs.Arg(0), *to, *note)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("→ %s · %s (%d reports went with it)", *to, fs.Arg(0), n)
	display(f, msg)
	fmt.Println(msg)
	return nil
}

// actArgs maps each `fleet admiral act` verb to the tmux command it runs
// for one admiral: M-R's y/n reset, M-P's profile picker, M-r's quote picker.
var actArgs = map[string]func(f *fleet.Fleet, adm string) []string{
	"reset": func(f *fleet.Fleet, adm string) []string { return confirmResetArgsOf(f.Exe, adm) },
	"pick":  pickPopupArgsOf,
	"reply": replyPopupArgsOf,
}

// cmdAdmiralAct is behind M-R, M-P and M-r: `fleet admiral act reset|pick|reply --pane %N`.
// Focused on an admiral pane it acts on that admiral; with one admiral it
// acts on main; otherwise it asks which, never guessing main (DESIGN §6.12).
func cmdAdmiralAct(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("admiral act", flag.ContinueOnError)
	pane := fs.String("pane", "", "focused pane id")
	menu := fs.Bool("menu", false, "the menu popup's side of the admiral picker (internal)")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() != 1 {
		return fmt.Errorf("usage: fleet admiral act reset|pick|reply [--pane %%N]")
	}
	verb := fs.Arg(0)
	args0, ok := actArgs[verb]
	if !ok {
		return fmt.Errorf("unknown verb %q", verb)
	}
	names := actAdmirals(f)
	if *menu {
		return runMenu(admiralItems(f, verb, names))
	}
	run := func(adm string) error {
		_, err := f.T.Run(args0(f, adm)...)
		return err
	}
	if len(names) == 1 {
		return run(supervisor.Main)
	}
	for _, p := range func() []string {
		ps, _ := f.T.ListPanes("")
		var out []string
		for _, q := range ps {
			if q.ID == *pane && q.Role == "sup" {
				a := q.Admiral
				if a == "" {
					a = supervisor.Main
				}
				out = append(out, a)
			}
		}
		return out
	}() {
		return run(p)
	}
	return admiralMenu(f, verb, names)
}

// actAdmirals are the admirals `fleet admiral act` can act on.
func actAdmirals(f *fleet.Fleet) []string {
	var names []string
	for _, n := range f.AdmiralNames() {
		if !supervisor.IsExternal(f.Home, n) { // no pane to reset or swap (ADR-159)
			names = append(names, n)
		}
	}
	return names
}

// The admiral pickers are menu popups like the card menu (ADR-292): tmux
// 3.8 lets busy panes write over a display-menu. The popup runs the same
// command with --menu, which builds the same items.

// admiralMenu asks which admiral a key press means.
func admiralMenu(f *fleet.Fleet, verb string, names []string) error {
	items := admiralItems(f, verb, names)
	_, err := popupMenu(f, menuPopupArgs(" "+verb+" which admiral? ",
		tools.Quote(f.Exe)+" admiral act "+verb+" --menu", -1, 0, items), items)
	return err
}

// admiralItems: one row per admiral, keys 1-9, running verb's command.
func admiralItems(f *fleet.Fleet, verb string, names []string) []menuItem {
	items := make([]menuItem, 0, len(names))
	for i, n := range names {
		items = append(items, menuItem{label: n, key: digitKey(i), args: actArgs[verb](f, n)})
	}
	return items
}

// digitKey is the key of the i-th row of a picker: 1-9, then none.
func digitKey(i int) string {
	if i < 9 {
		return fmt.Sprint(i + 1)
	}
	return ""
}

// ownerMenu asks which admiral takes agent, in a menu of the others.
func ownerMenu(f *fleet.Fleet, agent string) error {
	items := ownerItems(f, agent)
	if len(items) == 0 {
		display(f, "only one admiral · fleet admiral add <name>")
		return nil
	}
	_, err := popupMenu(f, menuPopupArgs(" hand "+agent+" to ",
		tools.Quote(f.Exe)+" admiral give "+tools.Quote(agent)+" --menu", -1, 0, items), items)
	return err
}

// ownerItems: one row per admiral other than agent's owner, with its profile.
func ownerItems(f *fleet.Fleet, agent string) []menuItem {
	cur := f.OwnerOf(agent)
	var items []menuItem
	for _, ad := range f.AdmiralNames() {
		if ad == cur {
			continue
		}
		prof := f.Prefs.AdmiralProfile()
		if s := supervisor.CurrentOf(f.Home, f.T, mainTarget(), ad); s.Profile != "" {
			prof = s.Profile
		}
		items = append(items, menuItem{label: "● " + ad + " · " + prof, key: digitKey(len(items)),
			args: []string{"run-shell", "-b", tools.Silent(tools.Quote(f.Exe) + " admiral give " + tools.Quote(agent) + " --to " + tools.Quote(ad))}})
	}
	return items
}

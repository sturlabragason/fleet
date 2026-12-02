package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
	"github.com/sturlabragason/fleet/internal/watch"
)

func cmdUp(f *fleet.Fleet, args []string) error {
	t := f.T
	log := logx.For("up")
	args, still := cutFlag(args, "--no-anim")
	noAttach, explicit, monitors, err := parseUpArgs(args)
	if err != nil {
		return err
	}
	bannerDone, bannerStop := startBanner(still || noAttach)
	defer bannerStop()
	prof, warns, err := resolveAdmiralProfile(explicit, f.Profiles, os.Getenv, supervisor.LoadChoice(f.Home), f.Prefs.AdmiralProfile())
	if err != nil {
		return err
	}
	target := fleet.Session + ":main"
	if _, err := t.Run("has-session", "-t", "="+fleet.Session); err != nil || !windowExists(f, "main") {
		sl, err := supervisorCmd(f, prof, "")
		if err != nil {
			return err
		}
		var a []string
		if t.HasSession(fleet.Session) {
			a = []string{"new-window", "-d", "-t", fleet.Session + ":", "-n", "main"}
		} else {
			a = []string{"new-session", "-d", "-s", fleet.Session, "-n", "main", "-x", "300", "-y", "80"}
		}
		a = append(a, "-P", "-F", "#{pane_id}", "-c", sl.Dir)
		for _, e := range sl.Env {
			a = append(a, "-e", e)
		}
		sup, err := t.Run(append(a, sl.Cmd)...)
		if err != nil {
			return err
		}
		t.SetPaneOption(sup, "@role", "sup")
		t.SetPaneOption(sup, "remain-on-exit", "on")
		t.SetPaneOption(sup, "@fleet_admiral_profile", sl.Profile)
		if explicit != "" {
			saveChoice(f, explicit)
		}
		if err := supervisor.Save(f.Home, supervisor.Session{SessionID: sl.ID, Profile: sl.Profile, PaneID: sup, Started: time.Now(), Dir: sl.Dir, Generation: 1, Driver: sl.Driver}); err != nil {
			log.Error("save admiral session", "err", err)
		}
		log.Info("created main window", "sup", sup)
	} else if explicit != "" {
		upSwap(f, explicit)
	}
	ensureAdmirals(f)
	retheme(f)
	ensureOverview(f, target)
	configure(f)
	// One watcher per fleet keeps status fresh whatever is open (ADR-49).
	startWatcher(f)
	warnAdmiral(f, warns)
	switch {
	case monitors == 2:
		if err := splitMonitors(f); err != nil {
			log.Error("two monitors", "err", err)
		}
	case monitors == 1 && twoMonitors(f):
		if err := joinMonitors(f); err != nil {
			log.Error("one monitor", "err", err)
		}
	default:
		if err := wall.New(t, fleet.Session).Apply(); err != nil {
			log.Error("apply", "err", err)
		}
	}
	attach := term.IsTerminal(int(os.Stdin.Fd())) && !noAttach
	if twoMonitors(f) {
		if w := admiralTarget(f); w != "" {
			target = fleet.Session + ":" + w
		}
		if monitors == 2 {
			if !attach {
				fmt.Println("fleet is up on two monitors.\n  monitor 1: tmux -L fleet attach -t fleet:" + admiralWindow + "\n  monitor 2: fleet wall attach")
				return nil
			}
			if line, err := openWallTerminal(f); err != nil {
				fmt.Fprintf(os.Stderr, "fleet: could not open the wall's terminal: %v\nrun `fleet wall attach` in a second terminal\n", err)
			} else {
				log.Info("wall terminal", "cmd", line)
			}
		}
	}
	if !attach {
		fmt.Println("fleet is up. attach with: tmux -L fleet attach -t fleet:main")
		return nil
	}
	t.Run("select-window", "-t", target)
	bannerDone()
	return attachTmux("attach-session", "-t", target)
}

func windowExists(f *fleet.Fleet, name string) bool {
	out, _ := f.T.Run("list-windows", "-t", fleet.Session, "-F", "#{window_name}")
	return slices.Contains(strings.Split(out, "\n"), name)
}

// retheme makes a theme change take effect on `fleet up` without touching a
// single agent (ADR-55). The global chrome is re-set by configure and the
// overview pane is respawned by ensureOverview, but two things cache the old
// palette: the agent pane borders, whose colour is a pane option written on a
// status transition, and the watcher process, which was started before the
// change and would write the old hex back. So the stale status tags are
// dropped — the next refresh re-tags every pane from the new palette — and the
// watcher is stopped by its own pid, for startWatcher to start again.
func retheme(f *fleet.Fleet) { rethemeWith(f, true) }

// rethemeWith is retheme; stopWatcher false is the watcher itself applying
// the palette it just loaded, so there is no stale watcher to stop.
func rethemeWith(f *fleet.Fleet, stopWatcher bool) {
	rethemeTo(f, theme.Active().Name, stopWatcher)
}

// rethemeTo is rethemeWith for palette name, for a caller off the goroutine
// that owns the active palette (the theme picker, ADR-175).
func rethemeTo(f *fleet.Fleet, name string, stopWatcher bool) {
	cur, _ := f.T.Run("show-options", "-qv", "-t", fleet.Session, "@fleet_theme")
	if strings.TrimSpace(cur) == name {
		return
	}
	log := logx.For("theme")
	log.Info("palette changed", "theme", name)
	dropStatusTags(f)
	if pid, ok := watch.Running(f.Home); stopWatcher && ok {
		if err := sysx.Kill(pid, syscall.SIGTERM); err != nil {
			log.Error("stop watcher for the new palette", "pid", pid, "err", err)
		} else {
			waitWatcherGone(f.Home, pid, 5*time.Second)
		}
	}
	f.T.Run("set-option", "-t", fleet.Session, "@fleet_theme", name)
}

// dropStatusTags unsets every agent pane's status tag, so the next refresh
// re-draws each border from the active palette.
func dropStatusTags(f *fleet.Fleet) {
	panes, _ := f.T.ListPanes("")
	for _, p := range panes {
		if p.Agent != "" && p.Status != "" {
			f.T.UnsetPaneOption(p.ID, "@fleet_status")
		}
	}
}

func ensureOverview(f *fleet.Fleet, target string) {
	t := f.T
	panes, _ := t.ListPanes(target)
	uiCmd := tools.ShellCommand([]string{f.Exe, "ui"})
	for _, p := range panes {
		if p.Role == "ov" {
			if p.Dead || t.PaneOption(p.ID, "@fleet_theme") != theme.Active().Name {
				t.Run("respawn-pane", "-k", "-t", p.ID, uiCmd)
				t.SetPaneOption(p.ID, "@fleet_theme", theme.Active().Name)
			}
			return
		}
	}
	for _, p := range panes {
		if p.Role == "sup" && p.Dead {
			t.Run("respawn-pane", "-t", p.ID)
			t.UnsetPaneOption(p.ID, "@fleet_exit_told")
		}
	}
	ov, err := t.Run("split-window", "-d", "-h", "-t", target, "-P", "-F", "#{pane_id}", uiCmd)
	if err != nil {
		return
	}
	t.SetPaneOption(ov, "@role", "ov")
	t.SetPaneOption(ov, "remain-on-exit", "on")
	t.SetPaneOption(ov, "@fleet_theme", theme.Active().Name)
}

// wallUsage lists the `fleet wall` verbs.
const wallUsage = "fleet wall attach|apply|refresh|preset N|sup|side|chips|emphasis|show NAME|hide NAME|add NAME|next|prev|untarget|undo|pin NAME|hide-all|restore|toggle-all|admiral-show NAME|admiral-hide NAME [--keep-focus] [--notify]"

// pinMsg says what a pin toggle did (the overview's p says the same).
func pinMsg(name string, on bool) string {
	if on {
		return name + " pinned ⚑"
	}
	return name + " unpinned"
}

func cmdWall(f *fleet.Fleet, args []string) error {
	w := wall.New(f.T, fleet.Session)
	// --keep-focus (the right-click menu): show and add leave keyboard focus
	// where it is, as from the overview. --notify (also the menu): the result
	// line, or the error, goes to a tmux message instead of stdout/stderr.
	notify := false
	rest := args[:0:0]
	for _, a := range args {
		switch a {
		case "--keep-focus":
			w.KeepFocus = true
		case "--notify":
			notify = true
		default:
			rest = append(rest, a)
		}
	}
	args = rest
	if len(args) == 0 {
		return fmt.Errorf("usage: %s", wallUsage)
	}
	if args[0] == "attach" {
		return wallAttach(f)
	}
	say := func(msg string) {
		if msg == "" {
			return
		}
		if notify {
			f.T.Run("display-message", "-d", "3000", "-t", w.Target, msg)
			return
		}
		fmt.Println(msg)
	}
	msg, err := wallVerb(f, w, args)
	if err != nil && notify {
		say("wall " + args[0] + ": " + err.Error())
		return nil
	}
	say(msg)
	return err
}

// wallVerb runs one `fleet wall` verb and returns its result line ("" for
// the verbs the tmux key bindings run silently).
func wallVerb(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	named := func() (name, pane string, err error) {
		if len(args) < 2 {
			return "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		pane, err = f.Pane(args[1])
		return args[1], pane, err
	}
	// show and add wake a parked agent first (#45); woken prefixes the result.
	woken := ""
	waking := func() (name, pane string, err error) {
		if len(args) < 2 {
			return "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		pane, woke, err := f.PaneOrWake(args[1])
		if woke {
			woken = "woke " + args[1] + "; "
		}
		return args[1], pane, err
	}
	switch args[0] {
	case "apply":
		return "", w.Apply()
	case "refresh":
		// Cached: used by the pane-focus-in hook, which fires constantly.
		return "", w.ApplyCached()
	case "preset":
		if len(args) < 2 {
			return "", fmt.Errorf("usage: fleet wall preset 1|2|4|6|9|m")
		}
		return "", w.SetPreset(args[1])
	case "sup":
		return "", w.ToggleSup()
	case "admiral-show", "admiral-hide":
		if len(args) < 2 {
			return "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		if args[0] == "admiral-hide" {
			return wall.AdmiralMsg(args[1], false), w.HideAdmiral(args[1])
		}
		shown, err := w.ShowAdmiral(args[1])
		if err != nil {
			return "", err
		}
		if !shown {
			return wall.NoRoomMsg, nil
		}
		return wall.AdmiralMsg(args[1], true), nil
	case "side":
		return "", w.SwapSide()
	case "chips":
		return "", w.ToggleChips()
	case "emphasis":
		return "", w.ToggleEmphasis()
	case "hide-focused":
		return "", w.HideFocused()
	case "untarget":
		return "", w.Untarget()
	case "hide-all":
		n, err := w.HideAll()
		return wall.HiddenAllMsg(n), err
	case "restore":
		n, err := w.Restore()
		return wall.RestoredMsg(n), err
	case "toggle-all":
		return w.ToggleAll()
	case "undo":
		msg, _, err := w.Undo()
		return msg, err
	case "pin":
		name, p, err := named()
		if err != nil {
			return "", err
		}
		on, err := w.TogglePin(p)
		if err != nil {
			return "", err
		}
		return pinMsg(name, on), nil
	case "next", "prev":
		dir := 1
		if args[0] == "prev" {
			dir = -1
		}
		name, ok, err := w.Next(dir)
		switch {
		case err != nil:
			return "", err
		case name == "":
			return wall.NothingWaitingMsg, nil
		case !ok:
			return wall.FullMsg, nil
		}
		return "", nil
	case "add":
		name, p, err := waking()
		if err != nil {
			return "", err
		}
		wasOn := w.OnWall()[name]
		ok, err := w.Add(p)
		switch {
		case err != nil:
			return "", err
		case !ok:
			return woken + wall.AddFullMsg, nil
		case wasOn:
			return woken + name + " on wall", nil
		}
		return woken + name + " added to wall", nil
	case "hide":
		name, p, err := named()
		if err != nil {
			return "", err
		}
		return name + " off wall", w.Hide(p)
	case "show":
		name, p, err := waking()
		if err != nil {
			return "", err
		}
		before, wasOn := w.TargetAgent(), w.OnWall()[name]
		ok, err := w.Show(p)
		switch {
		case err != nil:
			return "", err
		case !ok:
			// display-message goes nowhere from a plain shell, so say it here too.
			return woken + wall.FullMsg, nil
		}
		return woken + wall.ShownMsg(name, before, wasOn, before != "" && w.OnWall()[before]), nil
	}
	return "", fmt.Errorf("unknown wall command %q", args[0])
}

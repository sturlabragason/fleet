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
	"github.com/sturlabragason/fleet/internal/sidepane"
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
	created := false
	if t.HasSession(fleet.Session) && !windowExists(f, "main") && twoMonitors(f) {
		ensureIdle(f) // main closed under two monitors: the idle pane is main again (ADR-316)
	}
	if _, err := t.Run("has-session", "-t", "="+fleet.Session); err != nil || !windowExists(f, "main") {
		sl, old, resumed := rebootLaunch(f, supervisor.Main, explicit)
		if !resumed {
			if sl, err = supervisorCmd(f, prof, ""); err != nil {
				return err
			}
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
		if resumed {
			settleRebootResume(f, supervisor.Main, sup, old, sl)
		} else if err := supervisor.Save(f.Home, supervisor.Session{SessionID: sl.ID, Profile: sl.Profile, PaneID: sup, Started: time.Now(), Dir: sl.Dir, Generation: 1, Driver: sl.Driver}); err != nil {
			log.Error("save admiral session", "err", err)
		}
		created = true
		log.Info("created main window", "sup", sup)
	} else if explicit != "" {
		upSwap(f, explicit)
	}
	ensureAdmirals(f)
	reattachDisplay(f, os.Getenv)
	retheme(f)
	ensureOverview(f, target)
	configure(f)
	// One watcher per fleet keeps status fresh whatever is open (ADR-49).
	startWatcher(f)
	warnAdmiral(f, warns)
	if monitors == 2 && !t.HasSession(wallSession) {
		t.Run("set-option", "-g", monitorsWaitOpt, "1")
	}
	switch {
	case monitors == 1 && twoMonitors(f), monitors == 0 && orphanedMonitors(f):
		if err := joinMonitors(f); err != nil {
			log.Error("one monitor", "err", err)
		}
	case monitors == 2 || monitors == 0 && twoMonitors(f):
		if err := splitMonitors(f); err != nil {
			log.Error("two monitors", "err", err)
		}
	default:
		if err := wall.New(t, fleet.Session).Apply(); err != nil {
			log.Error("apply", "err", err)
		}
	}
	if created {
		openDefaultSidepanes(f)
	}
	attach := term.IsTerminal(int(os.Stdin.Fd())) && !noAttach
	if twoMonitors(f) {
		if w := overviewWindow(f); w != "" {
			target = fleet.Session + ":" + w
		}
		if monitors == 2 {
			if !attach {
				fmt.Println("fleet is up on two monitors.\n  monitor 1 (admiral + overview): tmux -L " + fleet.Socket + " attach -t fleet:" + admiralWindow + "\n  monitor 2 (wall): fleet wall attach")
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
		fmt.Println("fleet is up. attach with: tmux -L " + fleet.Socket + " attach -t fleet:main")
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

// ensureOverview respawns the overview wherever it is (main, or beside the
// admirals on two monitors) when it died or shows an old theme, and makes one
// in target when there is none.
func ensureOverview(f *fleet.Fleet, target string) {
	t := f.T
	uiCmd := tools.ShellCommand([]string{f.Exe, "ui"})
	if p := overviewPane(f); p.ID != "" {
		if p.Dead || t.PaneOption(p.ID, "@fleet_theme") != theme.Active().Name {
			t.Run("respawn-pane", "-k", "-t", p.ID, uiCmd)
			t.SetPaneOption(p.ID, "@fleet_theme", theme.Active().Name)
		}
		return
	}
	panes, _ := t.ListPanes(target)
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

// openDefaultSidepanes puts the [sidepanes] open views (default: panels,
// with the For-you feed) in the side column of a new main window (ADR-335).
// Closing one keeps it closed until the next new main window.
func openDefaultSidepanes(f *fleet.Fleet) {
	w := wall.New(f.T, fleet.Session)
	for _, name := range sidepane.DefaultOpen() {
		if _, err := sidepane.Show(f.T, w, fleet.Session, f.Exe, name); err != nil {
			logx.For("up").Warn("open side pane", "view", name, "err", err)
		}
	}
}

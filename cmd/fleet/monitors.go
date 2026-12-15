package main

// Two-monitor mode (DESIGN §5a, ADR-108, ADR-316): the admiral window on
// monitor 1 holds the admirals, a third of it wide, beside the overview, and
// a second tmux session grouped with the fleet session shows the main
// window, the wall alone, on monitor 2. A grouped
// session shares every window, so both terminals drive the same agents;
// each client picks its own current window, and each window is sized by
// the one client looking at it.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

const (
	// wallSession is the session monitor 2 attaches to. Its name extends the
	// fleet session's, so `list-panes -a` lists the fleet session's rows first
	// and the duplicate rows of the shared windows are the ones dropped.
	wallSession = fleet.Session + "-wall"
	// admiralWindow holds the admirals while they are off the main window.
	admiralWindow = "admiral"
	// monitorsOpt (global) is "2" while two-monitor mode is on, so a plain
	// `fleet up` attaches to the admiral's window, not to the wall's.
	monitorsOpt = wall.MonitorsOption
	// monitorsWaitOpt (global) is "1" from `fleet up --monitors 2` until
	// monitor 2 first attaches, so a wall session that does not exist yet
	// is not taken for one that closed.
	monitorsWaitOpt = "@fleet_monitors_wait"
)

// twoMonitors reports whether two-monitor mode is on.
func twoMonitors(f *fleet.Fleet) bool { return wall.New(f.T, fleet.Session).TwoMonitors() }

// orphanedMonitors reports whether two-monitor mode is on with monitor 2
// gone: the wall session died with its terminal (destroy-unattached) and no
// `fleet up --monitors 2` is waiting for its first attach. Plain `fleet up`
// and `fleet wall apply` then put everything back in one window.
func orphanedMonitors(f *fleet.Fleet) bool {
	if !twoMonitors(f) || f.T.HasSession(wallSession) {
		return false
	}
	v, _ := f.T.Run("show-options", "-gqv", monitorsWaitOpt)
	return strings.TrimSpace(v) != "1"
}

// splitMonitors moves every admiral in the main window into the admiral
// window (main first, the others stacked under it), puts the overview right
// of them, and lays the wall out alone in main (ADR-316). Run again, it
// moves only what is still in main, so it also converts the mirror layout of
// ADR-315 and repairs a half-done split.
func splitMonitors(f *fleet.Fleet) error {
	f.T.Run("set-option", "-g", monitorsOpt, "2")
	ensureIdle(f)
	moved, err := moveAdmirals(f)
	if err != nil {
		return err
	}
	if err := moveOverview(f); err != nil {
		return err
	}
	logx.For("monitors").Info("two monitors", "moved", moved)
	err = wall.New(f.T, fleet.Session).Apply()
	layoutMonitors(f)
	return err
}

// moveAdmirals breaks the admirals in the main window out into the admiral
// window and returns how many it moved. Admirals already elsewhere (Alt-s)
// stay where they are.
func moveAdmirals(f *fleet.Fleet) (int, error) {
	panes, err := f.T.ListPanes(fleet.Session + ":main")
	if err != nil {
		return 0, err
	}
	var sups []tmux.PaneInfo
	for _, p := range panes {
		if p.Role != "sup" {
			continue
		}
		if isMain(p) {
			sups = append([]tmux.PaneInfo{p}, sups...)
		} else {
			sups = append(sups, p)
		}
	}
	if len(sups) == 0 {
		return 0, nil
	}
	first := sups[0].ID
	if win := admiralWindowID(f); win != "" {
		_, err = f.T.Run("join-pane", "-d", "-h", "-b", "-f", "-s", first, "-t", win)
	} else {
		_, err = f.T.Run("break-pane", "-d", "-s", first, "-t", fleet.Session+":", "-n", admiralWindow)
	}
	if err != nil {
		return 0, err
	}
	for _, p := range sups[1:] {
		if _, err := f.T.Run("join-pane", "-d", "-v", "-s", p.ID, "-t", first); err != nil {
			return 0, err
		}
	}
	return len(sups), nil
}

// moveOverview puts the overview right of the admirals at full height, or
// alone in the admiral window when they are hidden. The idle pane joins
// main first when the overview was the last pane there.
func moveOverview(f *fleet.Fleet) error {
	ov := overviewPane(f)
	if ov.ID == "" || ov.Window != "main" {
		return nil
	}
	cmd := []string{"break-pane", "-d", "-s", ov.ID, "-t", fleet.Session + ":", "-n", admiralWindow}
	if win := admiralWindowID(f); win != "" {
		cmd = []string{"join-pane", "-d", "-h", "-f", "-s", ov.ID, "-t", win}
	}
	_, err := wall.New(f.T, fleet.Session).Leave(ov.ID, cmd...)
	return err
}

// ensureIdle makes sure the idle pane (`fleet ui --mirror`, ADR-316) exists:
// parked in its hidden window, or as the main window itself when main is
// gone. It respawns one that died or shows an old theme, and kills mirrors
// anywhere else (ADR-315 put one beside the admiral).
func ensureIdle(f *fleet.Fleet) {
	cmd := tools.ShellCommand([]string{f.Exe, "ui", "--mirror"})
	name := theme.Active().Name
	panes, _ := f.T.ListPanes("")
	found := false
	for _, p := range panes {
		if p.Session != fleet.Session || p.Role != fleet.RoleMirror {
			continue
		}
		if found || p.Window != "main" && p.Window != wall.IdleWindow {
			f.T.Run("kill-pane", "-t", p.ID)
			continue
		}
		found = true
		if p.Window == wall.IdleWindow && !windowExists(f, "main") {
			f.T.Run("rename-window", "-t", p.WindowID, "main")
		}
		if p.Dead || f.T.PaneOption(p.ID, "@fleet_theme") != name {
			f.T.Run("respawn-pane", "-k", "-t", p.ID, cmd)
			f.T.SetPaneOption(p.ID, "@fleet_theme", name)
		}
	}
	if found {
		return
	}
	win := wall.IdleWindow
	if !windowExists(f, "main") {
		win = "main"
	}
	id, err := f.T.Run("new-window", "-d", "-t", fleet.Session+":", "-n", win, "-P", "-F", "#{pane_id}", cmd)
	if err != nil {
		logx.For("monitors").Error("idle pane", "err", err)
		return
	}
	f.T.SetPaneOption(id, "@role", fleet.RoleMirror)
	f.T.SetPaneOption(id, "remain-on-exit", "on")
	f.T.SetPaneOption(id, "@fleet_theme", name)
}

// sizeAdmiralColumn makes the admiral column of window win a third of its
// width. The client-resized and client-attached hooks run it through
// `fleet wall apply`, so the split follows monitor 1's terminal.
func sizeAdmiralColumn(f *fleet.Fleet, win string) {
	out, err := f.T.Run("display-message", "-p", "-t", win, "#{window_width}")
	if err != nil {
		return
	}
	w, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || w <= 0 {
		return
	}
	panes, _ := f.T.ListPanes(win)
	for _, p := range panes {
		if p.Role == "sup" {
			f.T.Run("resize-pane", "-t", p.ID, "-x", strconv.Itoa(admiralCols(w)))
			return
		}
	}
}

// admiralCols is a third of a w-column window, less the border.
func admiralCols(w int) int { return max((w-1)/3, 1) }

// layoutMonitors is the two-monitor part of `fleet wall apply` and `fleet
// wall sup`: it keeps the admiral column at a third of monitor 1.
func layoutMonitors(f *fleet.Fleet) {
	if !twoMonitors(f) {
		return
	}
	if win := overviewWindow(f); win != "" {
		sizeAdmiralColumn(f, win)
	}
}

// toggleMonitorAdmirals is Alt-s in two-monitor mode: it hides the admirals
// (the overview fills monitor 1) or shows them left of the overview again.
// Non-main admirals hidden on their own stay hidden, as with one monitor.
func toggleMonitorAdmirals(f *fleet.Fleet) error {
	ov := overviewPane(f)
	if ov.ID == "" || ov.Window == "main" {
		return wall.New(f.T, fleet.Session).ToggleSup()
	}
	panes, err := f.T.ListPanes("")
	if err != nil {
		return err
	}
	var shown, hidden []tmux.PaneInfo
	for _, p := range panes {
		if p.Session != fleet.Session || p.Role != "sup" {
			continue
		}
		switch {
		case p.WindowID == ov.WindowID:
			shown = append(shown, p)
		case isMain(p):
			hidden = append([]tmux.PaneInfo{p}, hidden...)
		case f.T.PaneOption(p.ID, wall.HiddenAdmiralOption) != "1":
			hidden = append(hidden, p)
		}
	}
	for _, p := range shown {
		if _, err := f.T.Run("break-pane", "-d", "-s", p.ID, "-t", fleet.Session+":", "-n", "sup-hidden"); err != nil {
			return err
		}
	}
	if len(shown) > 0 || len(hidden) == 0 {
		return nil
	}
	if _, err := f.T.Run("join-pane", "-d", "-h", "-b", "-f", "-s", hidden[0].ID, "-t", ov.ID); err != nil {
		return err
	}
	for i, p := range hidden[1:] {
		if _, err := f.T.Run("join-pane", "-d", "-v", "-s", p.ID, "-t", hidden[i].ID); err != nil {
			return err
		}
	}
	sizeAdmiralColumn(f, ov.WindowID)
	return nil
}

// joinMonitors undoes splitMonitors: the overview and the admirals come back
// into the main window, the idle pane goes, and the wall session is closed
// (its windows are the fleet session's, so no agent goes with it).
func joinMonitors(f *fleet.Fleet) error {
	f.T.Run("set-option", "-gu", monitorsOpt)
	f.T.Run("set-option", "-gu", monitorsWaitOpt)
	if f.T.HasSession(wallSession) {
		f.T.Run("kill-session", "-t", "="+wallSession)
	}
	if ov := overviewPane(f); ov.ID != "" && ov.Window != "main" {
		if main, err := f.T.ListPanes(fleet.Session + ":main"); err == nil && len(main) > 0 {
			f.T.Run("join-pane", "-d", "-h", "-s", ov.ID, "-t", main[0].ID)
		}
	}
	panes, _ := f.T.ListPanes("")
	for _, p := range panes {
		if p.Session == fleet.Session && p.Role == fleet.RoleMirror {
			f.T.Run("kill-pane", "-t", p.ID)
		}
	}
	w := wall.New(f.T, fleet.Session)
	s, err := w.Read()
	if err != nil {
		return err
	}
	if len(s.Sups) > 0 {
		return w.Apply()
	}
	return w.ToggleSup()
}

// isMain reports whether p is the main admiral's pane.
func isMain(p tmux.PaneInfo) bool { return p.Admiral == "" || p.Admiral == "main" }

// overviewPane is the overview's pane (@role=ov), zero when there is none.
func overviewPane(f *fleet.Fleet) tmux.PaneInfo {
	panes, _ := f.T.ListPanes("")
	for _, p := range panes {
		if p.Session == fleet.Session && p.Role == "ov" {
			return p
		}
	}
	return tmux.PaneInfo{}
}

// overviewWindow is monitor 1's window: the one holding the overview when
// two-monitor mode has moved it out of main, "" otherwise.
func overviewWindow(f *fleet.Fleet) string {
	if ov := overviewPane(f); ov.ID != "" && ov.Window != "main" {
		return ov.WindowID
	}
	return ""
}

// admiralWindowID is the admiral window's id, "" when there is none.
func admiralWindowID(f *fleet.Fleet) string {
	panes, _ := f.T.ListPanes("")
	for _, p := range panes {
		if p.Session == fleet.Session && p.Window == admiralWindow {
			return p.WindowID
		}
	}
	return ""
}

// attachTmux replaces fleet with `tmux attach`-like args on the fleet socket.
func attachTmux(args ...string) error {
	tm, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	env := []string{}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TMUX=") {
			env = append(env, e)
		}
	}
	return sysx.Exec(tm, append([]string{"tmux", "-L", fleet.Socket}, args...), env)
}

// wallAttach is `fleet wall attach`: this terminal shows the main window
// (the wall) through the wall session, whatever the other terminal
// shows. The session goes away when its terminal closes.
func wallAttach(f *fleet.Fleet) error {
	if !f.T.HasSession(fleet.Session) {
		return fmt.Errorf("fleet is not up; run fleet up --monitors 2")
	}
	if insideFleetTmux(os.Getenv("TMUX"), f.T.SocketPath()) {
		return fmt.Errorf("fleet wall attach runs in its own terminal, not inside fleet's tmux (it would nest the wall in itself); use fleet up --monitors 2")
	}
	if f.T.HasSession(wallSession) {
		f.T.Run("select-window", "-t", wallSession+":main")
		return attachTmux("attach-session", "-t", "="+wallSession)
	}
	return attachTmux(wallSessionArgs()...)
}

// insideFleetTmux reports whether $TMUX names fleet's own server socket.
func insideFleetTmux(tmuxEnv, socketPath string) bool {
	sock, _, _ := strings.Cut(tmuxEnv, ",")
	return sock != "" && sock == socketPath
}

// wallSessionArgs creates and attaches the wall session in one tmux call.
func wallSessionArgs() []string {
	return []string{
		"new-session", "-t", "=" + fleet.Session, "-s", wallSession, ";",
		"set-option", "-t", wallSession, "destroy-unattached", "on", ";",
		"set-option", "-gu", monitorsWaitOpt, ";",
		"select-window", "-t", wallSession + ":main",
	}
}

// knownTerminals are emulators fleet can open a window in, in the order it
// looks for them, with the args that run a command in a new window.
var knownTerminals = []struct {
	name string
	args []string
}{
	{"ptyxis", []string{"--"}},
	{"gnome-terminal", []string{"--window", "--"}},
	{"kitty", nil},
	{"foot", nil},
	{"alacritty", []string{"-e"}},
	{"wezterm", []string{"start", "--"}},
	{"ghostty", []string{"-e"}},
	{"konsole", []string{"-e"}},
	{"xterm", []string{"-e"}},
}

// terminalSpec is the terminal emulator as a companion (ADR-126):
// FLEET_TERMINAL, then [integrations.terminal] path (each its words, then
// the command), then $TERMINAL, then the first known emulator on PATH.
var terminalSpec = companion.Register(companion.Spec{
	Name:    "terminal",
	Env:     []string{"FLEET_TERMINAL"},
	Bins:    knownTerminalNames(),
	Feature: "opening the wall on a second monitor (fleet up --monitors 2)",
	Hint:    "set FLEET_TERMINAL or [integrations.terminal] path to your terminal and the flag that runs a command",
})

func knownTerminalNames() []string {
	var out []string
	for _, t := range knownTerminals {
		out = append(out, t.name)
	}
	return out
}

// terminalArgv is the command that opens a terminal window running cmd:
// FLEET_TERMINAL (its words, then cmd), else $TERMINAL (a known emulator's
// args, or -e), else the first known emulator on PATH. ok is false when
// none is found.
func terminalArgv(override, termEnv string, look func(string) (string, error), cmd []string) ([]string, bool) {
	if w := strings.Fields(override); len(w) > 0 {
		return append(w, cmd...), true
	}
	if w := strings.Fields(termEnv); len(w) > 0 {
		for _, t := range knownTerminals {
			if filepath.Base(w[0]) == t.name {
				return append(append(w, t.args...), cmd...), true
			}
		}
		return append(append(w, "-e"), cmd...), true
	}
	for _, t := range knownTerminals {
		if path, err := look(t.name); err == nil {
			return append(append([]string{path}, t.args...), cmd...), true
		}
	}
	return nil, false
}

// openWallTerminal opens a new terminal window running `fleet wall attach`.
// It returns the command it ran, or an error saying what to run by hand.
func openWallTerminal(f *fleet.Fleet) (string, error) {
	cmd := []string{f.Exe, "wall", "attach"}
	t, err := companion.Find(terminalSpec)
	var argv []string
	switch {
	case errors.Is(err, companion.ErrOff):
		return "", fmt.Errorf("no terminal: off by %s", t.Source)
	case err != nil && t.Source != "":
		return "", fmt.Errorf("terminal %s (from %s) not found", t.Path, t.Source)
	case err == nil && t.Source != "PATH":
		argv = t.Argv(cmd...)
	default:
		var ok bool
		if argv, ok = terminalArgv("", os.Getenv("TERMINAL"), exec.LookPath, cmd); !ok {
			return "", fmt.Errorf("no terminal found (set FLEET_TERMINAL or [integrations.terminal] path)")
		}
	}
	// Detached: the terminal outlives this command, so nothing cancels it.
	c := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	sysx.Detach(c)
	c.Env = sysx.DropOwner(nil)
	if err := c.Start(); err != nil {
		return "", err
	}
	_ = c.Process.Release() // only frees the handle; the terminal is already running
	line := tools.ShellCommand(argv)
	logx.For("monitors").Info("opened wall terminal", "argv", line)
	return line, nil
}

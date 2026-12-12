package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/proc"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// displayVars are what a clipboard tool (wl-paste, xclip) needs to reach the
// desktop; the same ones tmux copies into a session on attach.
var displayVars = []string{"WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP", "XDG_SESSION_TYPE"}

// reattachDisplay fixes admirals started before the desktop session existed,
// as `fleet up` from a systemd unit at boot does (ADR-297): with no
// WAYLAND_DISPLAY or DISPLAY they can't read a pasted image from the
// clipboard, and a running process can't be given them. Run from the desktop,
// it copies the display variables into the fleet session and restarts each
// such admiral on its own session (fleet admiral restart); one mid-turn gets
// a hint instead (ADR-323).
func reattachDisplay(f *fleet.Fleet, getenv func(string) string) {
	if getenv("WAYLAND_DISPLAY") == "" && getenv("DISPLAY") == "" {
		return
	}
	for _, k := range displayVars {
		if v := getenv(k); v != "" {
			if _, err := f.T.Run("set-environment", "-t", "="+fleet.Session, k, v); err != nil {
				logx.For("up").Warn("set session env", "var", k, "err", err)
			}
		}
	}
	panes, _ := f.T.ListPanes("")
	for _, adm := range headlessAdmirals(panes, func(pane string) int { return panePID(f, pane) }, proc.Env) {
		if f.AdmiralWorking(adm) {
			fmt.Fprintf(os.Stderr, "fleet: admiral %s started without a display and can't paste images; run `fleet admiral restart --name %s` once it is idle\n", adm, adm)
			continue
		}
		logx.For("up").Info("restart admiral started without a display", "admiral", adm)
		if err := restartAdmiralOf(f, adm); err != nil {
			fmt.Fprintln(os.Stderr, "fleet:", err)
		}
	}
}

// headlessAdmirals names the fleet session's admirals whose process has
// neither WAYLAND_DISPLAY nor DISPLAY. An unreadable environment counts as
// fine: fleet can't tell.
func headlessAdmirals(panes []tmux.PaneInfo, pid func(pane string) int, env func(pid int, key string) (string, bool)) []string {
	var out []string
	for _, p := range panes {
		if p.Role != "sup" || p.Session != fleet.Session || p.Dead {
			continue
		}
		n := pid(p.ID)
		if n <= 0 {
			continue
		}
		w, ok := env(n, "WAYLAND_DISPLAY")
		d, _ := env(n, "DISPLAY")
		if !ok || w != "" || d != "" {
			continue
		}
		adm := p.Admiral
		if adm == "" {
			adm = supervisor.Main
		}
		out = append(out, adm)
	}
	return out
}

// panePID is the pid of pane's process; 0 when unknown.
func panePID(f *fleet.Fleet, pane string) int {
	out, err := f.T.Run("display-message", "-p", "-t", pane, "#{pane_pid}")
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

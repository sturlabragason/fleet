package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

// Registered here, not in fleetCmds' literal, to keep that table's alignment.
func init() { fleetCmds["sidepane"] = cmdSidepane }

// cmdSidepane opens, closes and lists side panes, the live TUI views beside
// the admiral (ADR-261); `run` is what the pane itself runs.
func cmdSidepane(f *fleet.Fleet, args []string) error {
	if len(args) == 0 || args[0] == "ls" {
		return sidepaneList(f)
	}
	if len(args) == 1 && slices.Contains([]string{"fold", "unfold", "fold-toggle"}, args[0]) {
		args = append(args, "")
	}
	if len(args) != 2 {
		return errors.New(sidepane.Usage)
	}
	if args[0] == "run" {
		return sidepaneRun(f, args[1])
	}
	msg, err := sidepane.Do(f.T, wall.New(f.T, fleet.Session), fleet.Session, f.Exe, args[0], args[1])
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}

func sidepaneList(f *fleet.Fleet) error {
	open := map[string]string{}
	if ps, err := sidepane.List(f.T, fleet.Session); err == nil {
		for _, p := range ps {
			open[p.Name] = "open, in window " + sidepane.Window(p.Name)
			if p.Shown {
				open[p.Name] = "shown"
			}
		}
	}
	for _, v := range sidepane.Views() {
		state := open[v.Name]
		if state == "" {
			state = "closed"
		}
		fmt.Printf("%-8s %-12s %s\n", v.Name, state, v.Line)
	}
	return nil
}

func sidepaneRun(f *fleet.Fleet, name string) error {
	v, err := sidepane.Lookup(name)
	if err != nil {
		return err
	}
	cfg, err := sidepane.LoadConfig(v)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	defer stop()
	size := func() (int, int) {
		w, h, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			return 80, 24
		}
		return w, h
	}
	act := panelAct(f)
	if bind := paneBinds[v.Name]; bind != nil {
		v, act = bind(f, v)
	}
	act = closable(f, name, act)
	in := sidepaneInput(f)
	if in != nil {
		if old, err := term.MakeRaw(int(os.Stdin.Fd())); err == nil {
			defer func() { _ = term.Restore(int(os.Stdin.Fd()), old) }() // the pane is going away
		}
	}
	return sidepane.Run(ctx, os.Stdout, in, act, v, cfg, f.Home, size)
}

// closable runs the close key in the pane (ADR-336). The close goes
// through tmux's run-shell, so it finishes after this pane, which it kills,
// has gone.
func closable(f *fleet.Fleet, name string, act sidepane.Activate) sidepane.Activate {
	return func(ctx context.Context, target string) (string, error) {
		if target != sidepane.CloseTarget {
			return act(ctx, target)
		}
		if _, err := f.T.Run("run-shell", "-b", closeShell(f.Exe, name)); err != nil {
			return "", fmt.Errorf("close side pane %s: %w", name, err)
		}
		return "closing", nil
	}
}

// closeShell is the run-shell command that closes side pane name. It is
// silent: run-shell -b puts any output in view-mode over the current pane,
// which hid an agent's wall tile behind "side pane pomodoro closed".
func closeShell(exe, name string) string {
	return tools.Silent(tools.ShellCommand([]string{exe, "sidepane", "close", name}))
}

// sidepaneInput is the keyboard and mouse of a side pane: q and the
// title's [x] close it, and a view with rows takes its own (ADR-287); nil
// when the pane has no terminal. A click reaches the view only with tmux's
// mouse on, so it turns it on for the session if the user had it off.
func sidepaneInput(f *fleet.Fleet) io.Reader {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	if on, err := f.T.Run("show-options", "-Av", "-t", fleet.Session, "mouse"); err == nil && strings.TrimSpace(on) != "on" {
		if _, err := f.T.Run("set-option", "-t", fleet.Session, "mouse", "on"); err != nil {
			logx.For("sidepane").Warn("turn tmux mouse on", "err", err)
		}
	}
	return os.Stdin
}

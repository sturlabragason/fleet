package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"golang.org/x/term"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sidepane"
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
	return sidepane.Run(ctx, os.Stdout, v, cfg, f.Home, size)
}

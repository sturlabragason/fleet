package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Registered here, not in fleetCmds' literal, to keep that table's alignment.
func init() {
	fleetCmds["checkpoints"] = cmdCheckpoints
	fleetCmds["rollback"] = cmdRollback
}

// agentWorktree is the worktree of agent name on the board, for the
// checkpoint commands (ADR-252).
func agentWorktree(f *fleet.Fleet, name string) (string, string, error) {
	a, ok := f.Store.Load().Agents[name]
	if !ok {
		return "", "", fmt.Errorf("no agent %q", name)
	}
	if a.Worktree == nil || a.Worktree.Path == "" {
		return "", "", fmt.Errorf("%s has no worktree, so no checkpoints", name)
	}
	return a.Worktree.Path, a.Status, nil
}

func cmdCheckpoints(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("checkpoints", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parseNamed(fs, args, "usage: fleet checkpoints [--json] <agent>")
	if err != nil {
		return err
	}
	name := pos[0]
	dir, _, err := agentWorktree(f, name)
	if err != nil {
		return err
	}
	cs, err := worktree.Checkpoints(context.Background(), dir, name)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, cs)
	}
	if len(cs) == 0 {
		fmt.Printf("%s has no checkpoints yet: one is saved each time a turn ends\n", name)
		return nil
	}
	for _, c := range slices.Backward(cs) {
		fmt.Printf("%3d  %s  %s\n", c.N, c.Time.Format("2006-01-02 15:04:05"), c.Commit[:12])
	}
	return nil
}

func cmdRollback(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
	force := fs.Bool("force", false, "roll back even while the agent is working")
	usage := "usage: fleet rollback [--force] <agent> [n]"
	pos, err := parseNamed(fs, args, usage)
	if err != nil || len(pos) > 2 {
		return errors.Join(err, errors.New(usage))
	}
	name, n := pos[0], 0
	if len(pos) == 2 {
		if n, err = strconv.Atoi(pos[1]); err != nil || n < 1 {
			return fmt.Errorf("%s: n is a checkpoint number from fleet checkpoints", usage)
		}
	}
	dir, st, err := agentWorktree(f, name)
	if err != nil {
		return err
	}
	if st == string(status.Working) && !*force {
		return fmt.Errorf("%s is working: wait for its turn to end, or --force", name)
	}
	saved, to, err := worktree.Rollback(context.Background(), dir, name, n)
	if err != nil {
		return err
	}
	fmt.Printf("rolled %s back to checkpoint %d; undo: fleet rollback %s %d\n", name, to.N, name, saved.N)
	return nil
}

// parseNamed parses fs's flags (bool only) wherever they stand and returns
// the positional arguments, the agent name first.
func parseNamed(fs *flag.FlagSet, args []string, usage string) ([]string, error) {
	var flags, pos []string
	for _, a := range args {
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
		} else {
			pos = append(pos, a)
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	if len(pos) == 0 || pos[0] == "" {
		return nil, errors.New(usage)
	}
	return pos, nil
}

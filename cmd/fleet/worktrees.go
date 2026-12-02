package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// cmdWorktrees lists the repo's leftover worktrees under <repo>.wt/ and,
// with --prune, removes the merged, clean ones nobody holds (ADR-79).
func cmdWorktrees(f *fleet.Fleet, args []string) error {
	b, bad := loadBoard(f.Store)
	return runWorktrees(b, bad, args, os.Stdout)
}

// bad is why the board or the closed records could not be read: listing
// goes on, a prune is refused.
func runWorktrees(b *board.Board, bad error, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("worktrees", flag.ContinueOnError)
	repo := fs.String("repo", "", "repo dir (default: the current directory)")
	asJSON := fs.Bool("json", false, "machine-readable output")
	prune := fs.Bool("prune", false, "remove the merged worktrees no live or parked agent holds")
	minAge := fs.Duration("min-age", 0, "with --prune, keep worktrees created or touched more recently than this")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	dir := *repo
	if dir == "" {
		dir = cwd
	}
	main, err := worktree.Main(dir)
	if err != nil {
		return err
	}
	held := map[string]string{}
	for _, a := range b.Agents {
		if a.Worktree == nil || a.Worktree.Path == "" {
			continue
		}
		held[a.Worktree.Path] = "live"
		if a.Status == string(status.Parked) {
			held[a.Worktree.Path] = "parked"
		}
	}
	results := fleet.ResultFiles(b)
	if err := holdClosed(b, bad, *prune, func(a *board.Agent) {
		if a.Worktree != nil && a.Worktree.Path != "" && held[a.Worktree.Path] == "" {
			held[a.Worktree.Path] = "closed"
		}
		if p, _, ok := fleet.ResultPath(a); ok {
			results = append(results, p)
		}
	}); err != nil {
		return err
	}
	es, err := worktree.Stale(main, cwd, held, results...)
	if err != nil {
		return err
	}
	if *prune {
		keepYoung(es, *minAge, time.Now())
		for _, r := range worktree.Prune(main, es) {
			for _, p := range r.Archived {
				fmt.Fprintf(out, "saved %s\n", p)
			}
			switch {
			case r.Err != nil:
				fmt.Fprintf(out, "kept %s: %v\n", r.Entry.Path, r.Err)
			case r.Entry.Gone:
				fmt.Fprintf(out, "pruned %s (directory gone)\n", r.Entry.Path)
			case r.Branch != "":
				fmt.Fprintf(out, "removed %s (%s), branch %s deleted\n", r.Entry.Path, worktree.HumanSize(r.Entry.Bytes), r.Branch)
			default:
				fmt.Fprintf(out, "removed %s (%s)\n", r.Entry.Path, worktree.HumanSize(r.Entry.Bytes))
			}
		}
		return nil
	}
	if *asJSON {
		if es == nil {
			es = []worktree.Entry{}
		}
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(es)
	}
	return writeWorktrees(out, es)
}

func writeWorktrees(out io.Writer, es []worktree.Entry) error {
	if len(es) == 0 {
		_, err := io.WriteString(out, "no worktrees\n")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tBRANCH\tSIZE\tMERGED\tDIRTY\tAGENT")
	var total int64
	pr := 0
	for _, e := range es {
		total += e.Bytes
		agent := "-"
		if e.Agent != "" {
			agent = e.Agent
		}
		merged, dirty, size := "?", yesNo(e.Dirty), worktree.HumanSize(e.Bytes)
		if e.ResultOnly {
			dirty = strings.Join(e.Results, ",")
		}
		if e.Merged != nil {
			merged = yesNo(*e.Merged)
		}
		if e.Unknown {
			dirty = "?"
		}
		if e.Gone {
			merged, dirty, size = "-", "-", "gone"
		}
		if e.Prunable {
			pr++
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.Branch, size, merged, dirty, agent)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "%d worktrees, %s; %d can be pruned (merged, clean or only result files, no live or parked agent): fleet worktrees --prune\n", len(es), worktree.HumanSize(total), pr)
	return err
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// loadBoard is the board and, when board.json or closed.json cannot be
// read, why: a broken file reads as no agents, which a prune must not trust.
func loadBoard(s *board.Store) (*board.Board, error) {
	b, err := s.LoadChecked()
	if err != nil {
		return s.Load(), err
	}
	return b, nil
}

// holdClosed calls hold with each agent closed within board.ClosedKeep:
// `fleet resume` can still bring it back into its worktree and branch, so a
// prune keeps them unless their work is in main (ADR-113, ADR-132). When the board or the records cannot be
// read (bad), a prune is refused rather than run as if there were no agents.
func holdClosed(b *board.Board, bad error, prune bool, hold func(*board.Agent)) error {
	if bad == nil {
		bad = b.ClosedErr()
	}
	if bad != nil {
		if prune {
			return fmt.Errorf("agents unknown, not pruning: %w", bad)
		}
		return nil
	}
	now := time.Now()
	for _, c := range b.ClosedRecords() {
		if now.Sub(c.At) <= board.ClosedKeep {
			hold(&c.Agent)
		}
	}
	return nil
}

// keepYoung clears Prunable on worktrees younger than minAge, by the newer
// mtime of the directory and its .git file: a fresh spawn's worktree sits at
// main's head and looks merged before its agent is on the board (ADR-260).
func keepYoung(es []worktree.Entry, minAge time.Duration, now time.Time) {
	if minAge <= 0 {
		return
	}
	for i := range es {
		e := &es[i]
		if !e.Prunable || e.Gone {
			continue
		}
		for _, p := range []string{e.Path, filepath.Join(e.Path, ".git")} {
			if fi, err := os.Stat(p); err != nil || now.Sub(fi.ModTime()) < minAge {
				e.Prunable = false
			}
		}
	}
}

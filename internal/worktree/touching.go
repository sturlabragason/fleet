package worktree

import (
	"context"
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Touching is `fleet touching` and fleet_touching: the other worktrees of
// dir's repo with the files they change, ignoring ignore. With files
// (relative to cwd, or repo-relative) only the worktrees that change one of
// them, with just those files; overlap reports that some do in a way that
// may conflict: a file that git merge-tree merges clean with this worktree's
// commits goes in Clean and alone sets no overlap (ADR-223). Unless all,
// worktrees whose work is in main and whose only uncommitted changes are
// untracked result files are left out and counted in left (ADR-132).
// ctx bounds the git calls that read changes.
func Touching(ctx context.Context, dir, cwd string, files, ignore []string, all bool) (ws []Worktree, overlap bool, left int, err error) {
	if ws, left, err = others(ctx, dir, all, ignore...); err != nil {
		return nil, false, 0, err
	}
	if len(files) == 0 {
		return ws, false, left, nil
	}
	top, err := topLevel(ctx, dir)
	if err != nil {
		return nil, false, 0, err
	}
	rel := make([]string, len(files))
	for i, f := range files {
		rel[i] = RepoRel(top, cwd, f)
	}
	ws = Overlap(ws, rel)
	if err := markClean(ctx, top, ws); err != nil {
		logx.For("worktree").Warn("merge-tree prediction failed; file overlap only", "err", err)
		for i := range ws {
			ws[i].Clean = nil
		}
	}
	for _, w := range ws {
		overlap = overlap || len(w.Clean) < len(w.Files)
	}
	return ws, overlap, left, nil
}

// markClean sets each worktree's Clean: the overlapping files that merge
// with this worktree's commits without a conflict, by git merge-tree
// (ADR-223). A file this worktree has not committed yet stays an overlap.
func markClean(ctx context.Context, top string, ws []Worktree) error {
	if len(ws) == 0 {
		return nil
	}
	cfg, err := LoadRepoConfig(top)
	if err != nil {
		return err
	}
	head, err := revParse(top, "HEAD")
	if err != nil {
		return err
	}
	dirty, err := uncommitted(ctx, top)
	if err != nil {
		return err
	}
	mine, err := changes(ctx, top)
	if err != nil {
		return err
	}
	ours := committed(mine, dirty)
	checks := make([]overlapCheck, len(ws))
	for i, w := range ws {
		checks[i] = overlapCheck{head: w.Head, files: w.Files}
		if needsTree(w.Files, ours, cfg.AppendOnly) {
			if checks[i].dirty, err = uncommitted(ctx, w.Path); err != nil {
				return fmt.Errorf("worktree %s: %w", w.Path, err)
			}
		}
	}
	vs, err := predict(ctx, top, head, ours, checks, cfg.AppendOnly)
	if err != nil {
		return err
	}
	for i := range ws {
		ws[i].Clean = sortStrings(vs[i].clean)
	}
	return nil
}

// TouchingText is Touching's answer as text; withFiles says files were
// asked about, left is how many merged worktrees were left out.
func TouchingText(ws []Worktree, withFiles bool, left int) string {
	var b strings.Builder
	if withFiles && len(ws) == 0 {
		b.WriteString("no other worktree touches these files\n")
	}
	for _, w := range ws {
		note := ""
		if len(w.Clean) > 0 && len(w.Clean) == len(w.Files) {
			note = "  overlaps, merges clean"
		}
		fmt.Fprintf(&b, "%s  %s  %d files%s\n", w.Path, w.Branch, len(w.Files), note)
		clean := map[string]bool{}
		for _, f := range w.Clean {
			clean[f] = true
		}
		for _, f := range w.Files {
			if clean[f] && note == "" {
				fmt.Fprintf(&b, "    %s  (merges clean)\n", f)
			} else {
				fmt.Fprintf(&b, "    %s\n", f)
			}
		}
	}
	if left > 0 {
		fmt.Fprintf(&b, "%d merged worktrees left out; fleet worktrees --prune removes them\n", left)
	}
	return b.String()
}

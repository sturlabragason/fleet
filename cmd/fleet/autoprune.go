package main

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Auto-prune (ADR-260): the watcher removes the merged, clean worktrees
// nobody holds, as `fleet worktrees --prune` would, in each repo an agent
// on the board or closed in the last day works in. Nobody ran the command
// by hand: 62 of 80 ai-fleet worktrees were prunable when this came in.
const (
	pruneFirst = 10 * time.Minute
	pruneEvery = 6 * time.Hour
	pruneAge   = time.Hour // spares a worktree a spawn is still setting up
)

func startPruner(ctx context.Context, f *fleet.Fleet) {
	go func() {
		t := time.NewTimer(pruneFirst)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			autoPrune(ctx, f)
			t.Reset(pruneEvery)
		}
	}()
}

// autoPrune runs one prune pass and logs what it removed or kept.
// The board is read again per repo: a pass over a large repo takes a while.
func autoPrune(ctx context.Context, f *fleet.Fleet) {
	log := logx.For("prune")
	b, _ := loadBoard(f.Store)
	for _, repo := range pruneRepos(b) {
		if ctx.Err() != nil {
			return
		}
		b, bad := loadBoard(f.Store)
		var out bytes.Buffer
		err := runWorktrees(b, bad, []string{"--repo", repo, "--prune", "--min-age", pruneAge.String()}, &out)
		for l := range strings.Lines(out.String()) {
			log.Info("worktree", "repo", repo, "line", strings.TrimSpace(l))
		}
		if err != nil {
			log.Warn("worktree prune", "repo", repo, "err", err)
		}
	}
}

// pruneRepos is the main checkout of each <repo>.wt/<name> worktree of an
// agent on the board or in the closed records, sorted.
func pruneRepos(b *board.Board) []string {
	var as []*board.Agent
	for _, a := range b.Agents {
		as = append(as, a)
	}
	for _, c := range b.ClosedRecords() {
		as = append(as, &c.Agent)
	}
	var out []string
	for _, a := range as {
		if a.Worktree == nil || a.Worktree.Path == "" {
			continue
		}
		parent := filepath.Dir(a.Worktree.Path)
		if repo, ok := strings.CutSuffix(parent, ".wt"); ok && !slices.Contains(out, repo) {
			out = append(out, repo)
		}
	}
	slices.Sort(out)
	return out
}

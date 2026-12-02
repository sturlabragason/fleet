package fleet

import (
	"context"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// checkpointTimeout bounds one checkpoint; git add -A over a big worktree
// can take a while, but a stuck git must not pile up goroutines.
const checkpointTimeout = 2 * time.Minute

// turnCheckpoint is an agent whose turn just ended and the worktree to save.
type turnCheckpoint struct{ name, dir string }

// turnEnded reports whether a status change ends an agent's turn and it has
// a worktree to checkpoint (ADR-252).
func turnEnded(a *board.Agent, prev, next string) bool {
	return a.Worktree != nil && a.Worktree.Path != "" &&
		prev == string(status.Working) && next == string(status.Idle)
}

// checkpoint saves an agent's worktree as its next turn checkpoint
// (ADR-252). A failure is logged: a checkpoint is a safety net, never a
// reason to fail what triggered it.
func (f *Fleet) checkpoint(name, dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
	defer cancel()
	c, made, err := worktree.Snapshot(ctx, dir, name)
	log := logx.For("checkpoint")
	switch {
	case err != nil:
		log.Warn("checkpoint", "agent", name, "dir", dir, "err", err)
	case made:
		log.Info("checkpoint", "agent", name, "n", c.N, "commit", c.Commit)
	}
}

// checkpointAgent is checkpoint for an agent on the board, by name.
func (f *Fleet) checkpointAgent(name string) {
	if a, ok := f.Store.Load().Agents[name]; ok && a.Worktree != nil && a.Worktree.Path != "" {
		f.checkpoint(name, a.Worktree.Path)
	}
}

// goOrRun runs job through f.Go when set (the overview and the MCP
// servers), else here, so a one-shot command or a test waits for it.
func (f *Fleet) goOrRun(job func()) {
	if f.Go != nil {
		f.Go(job)
		return
	}
	job()
}

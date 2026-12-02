package graph

import (
	"context"
	"fmt"
	"os/exec"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// AutoBuild is whether fleet builds a repo's graph on its own, after a merge
// and at a code spawn whose repo has no fresh graph (ADR-282): graphify is
// usable and [integrations.graphify] build is "merge", the default.
func AutoBuild(p *prefs.Prefs) bool {
	if BuildMode(p) != "merge" {
		return false
	}
	_, err := companion.Find(Spec)
	return err == nil
}

// StartBuild starts `exe graph -C dir` detached, at low priority (Build's
// companion run), so it outlives the caller and a spawn never waits on it.
// A build already running takes this one up as its rerun.
func StartBuild(ctx context.Context, exe, dir string) error {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), exe, "graph", "-C", dir)
	sysx.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start fleet graph: %w", err)
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			logx.For("graphify").Warn("background graph build failed", "dir", dir, "err", err)
		}
	}()
	return nil
}

package fleet

import (
	"context"
	"fmt"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/routes"
)

// spawnPreflight runs the config's [spawn] preflight in dir, the dir an
// agent is about to start in (its worktree when it has one), before any
// spawn, queue start, wake, adopt or resume puts a process there (ADR-340). Unset
// is no gate. It shares the route preflight's runner, timeout and output trim.
func spawnPreflight(name, dir string) error {
	command, err := prefs.LoadSpawnPreflight()
	if err != nil {
		return fmt.Errorf("spawn preflight: %w, so no agent was started", err)
	}
	why, out, ok := routes.RunPreflight(context.Background(), command, dir)
	if ok {
		return nil
	}
	logx.For("fleet").Warn("spawn preflight refused", "agent", name, "dir", dir, "why", why)
	return fmt.Errorf("spawn preflight %q failed in %s (%s), so no agent was started; fix what it says, then spawn again:\n%s",
		command, dir, why, out)
}

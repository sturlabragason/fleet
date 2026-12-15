package fleet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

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

// spawnWrap puts the config's [spawn] wrap in front of argv when wrap_when
// exits 0 in dir, the dir the agent starts in (ADR-341): a sandbox for some
// repos only. wrap_when "" wraps every agent; exit 1 leaves argv as it is;
// any other failure (a timeout, a missing command) refuses the start, so a
// broken check never runs an agent unwrapped. It runs at every start: spawn,
// queue start, wake, adopt and resume. An agent once wrapped stays wrapped
// until it is closed, whatever wrap_when says later: a wrapped agent can edit
// its own board entry (its dir), but not the marker in fleet's state dir.
func spawnWrap(name, dir string, argv []string) ([]string, error) {
	wrap, when, err := prefs.LoadSpawnWrap()
	if err != nil {
		return nil, fmt.Errorf("spawn wrap: %w, so no agent was started", err)
	}
	if wrap == "" {
		return argv, nil
	}
	marker := wrapMarker(name)
	why, out, ok := routes.RunPreflight(context.Background(), when, dir)
	switch {
	case ok:
	case why == "exit 1" && !exists(marker):
		return argv, nil
	case why == "exit 1":
		logx.For("fleet").Warn("spawn wrap kept: the agent ran wrapped before", "agent", name, "dir", dir)
	default:
		logx.For("fleet").Warn("spawn wrap check failed", "agent", name, "dir", dir, "why", why)
		return nil, fmt.Errorf("spawn wrap_when %q failed in %s (%s), so no agent was started; it must exit 0 (wrap) or 1 (no wrap):\n%s",
			when, dir, why, out)
	}
	err = os.MkdirAll(filepath.Dir(marker), 0o755)
	if err == nil {
		err = os.WriteFile(marker, []byte(dir+"\n"), 0o644)
	}
	if err != nil {
		return nil, fmt.Errorf("spawn wrap: record the wrap: %w, so no agent was started", err)
	}
	logx.For("fleet").Info("spawn wrapped", "agent", name, "dir", dir, "wrap", wrap)
	// sh runs wrap as written, quotes and all, then execs it with the agent's argv.
	return append([]string{"sh", "-c", "exec " + wrap + ` "$@"`, "fleet-wrap"}, argv...), nil
}

// wrapMarker is where fleet notes that an agent ran wrapped: under
// $XDG_STATE_HOME, outside ~/.fleet, so the wrap can keep it read-only.
func wrapMarker(name string) string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "fleet", "wrapped", name)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

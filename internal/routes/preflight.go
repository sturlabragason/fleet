package routes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/sysx"
)

// PreflightTimeout bounds a route's preflight: it checks a login, it is not
// a build.
const PreflightTimeout = time.Minute

// maxPreflightOut is how much of a failed preflight's output the error keeps:
// the end, where the reason usually is.
const maxPreflightOut = 2000

// CheckPreflight runs the route's preflight command in dir before a spawn
// through it (ADR-303). It returns nil when the route has none or it exits 0;
// otherwise an error with the command and its output, so the user can sign in
// or fix what it names before any agent starts. fleet_spawn route=NAME and
// fleet spawn --route NAME both call it after Fill.
func (r Route) CheckPreflight(ctx context.Context, dir string) error {
	if r.Preflight == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, PreflightTimeout)
	defer cancel()
	cmd := sysx.ShellCommand(ctx, r.Preflight)
	cmd.Dir = dir
	sysx.KillGroupOnCancel(cmd) // a login helper's children must not outlive the timeout
	cmd.WaitDelay = time.Second
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if err == nil {
		return nil
	}
	why := err.Error()
	var ee *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		why = "timed out after " + PreflightTimeout.String()
	case errors.As(err, &ee):
		why = fmt.Sprintf("exit %d", ee.ExitCode())
	}
	out := strings.TrimSpace(buf.String())
	if rs := []rune(out); len(rs) > maxPreflightOut {
		out = "…" + string(rs[len(rs)-maxPreflightOut+1:])
	}
	if out == "" {
		out = "(no output)"
	}
	return fmt.Errorf("route %s: preflight %q failed (%s), so no agent was started; sign in or fix what it says, then spawn again:\n%s",
		r.Name, r.Preflight, why, out)
}

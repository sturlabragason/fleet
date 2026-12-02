package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// publishTimeout bounds one batch's push and release: CI on main and the
// release workflow both run inside it.
const publishTimeout = 90 * time.Minute

// publishBatch pushes, and with grant release releases, local main once a
// repo's last CI handoff has landed (ADR-276). It runs in the background
// `fleet merge --handoff` process, so no agent holds a slot while CI on main
// and the release run; the outcome is filed as name's report.
func publishBatch(ctx context.Context, f *fleet.Fleet, name, dir, grant string) {
	text, err := publish(ctx, name, dir, grant)
	f.Published(name, text, err)
}

func publish(ctx context.Context, name, dir, grant string) (string, error) {
	top, err := worktree.Main(dir)
	if err != nil {
		return "[fleet] batch not published: " + err.Error(), err
	}
	base, rel, err := worktree.BaseTip(top)
	if err != nil {
		return "[fleet] batch not published: " + err.Error(), err
	}
	cfg, err := worktree.LoadRepoConfig(top)
	if err != nil {
		return "[fleet] batch not published: " + err.Error(), err
	}
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if grant == fleet.PublishRelease && cfg.Release != "" {
		cmd := sysx.ShellCommand(ctx, cfg.Release)
		cmd.Dir = top
		cmd.Env = append(os.Environ(), "FLEET_AGENT="+name, "FLEET_RELEASE_COMMIT="+rel)
		sysx.KillGroupOnCancel(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Sprintf("[fleet] release of %s at %.7s failed (%v). Last lines:\n%s\n", base, rel, err, tailLines(string(out), queueTail)), err
		}
		return fmt.Sprintf("[fleet] published %s at %.7s: %s", base, rel, tailLines(string(out), 1)), nil
	}
	if err := worktree.PushBase(ctx, top, base, rel); err != nil {
		return fmt.Sprintf("[fleet] push of %s at %.7s failed: %v", base, rel, err), err
	}
	text := fmt.Sprintf("[fleet] pushed %s at %.7s to %s.", base, rel, worktree.Remote)
	if grant == fleet.PublishRelease {
		text += " " + worktree.RepoConfigFile + " names no release command, so nothing was released."
	}
	return text, nil
}

// tailLines is the last n lines of s.
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

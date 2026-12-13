package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/sturlabragason/fleet/internal/browser"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/rmguard"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// cmdRmGuard is what the rm shim on an agent's PATH runs for a recursive rm
// (ADR-334): refuse a delete outside the agent's dir or across shared temp
// dirs, else run the realRm rm.
func cmdRmGuard(args []string) error {
	ctx := context.Background()
	name, home, _ := strings.Cut(os.Getenv(sysx.OwnerEnv), "@")
	if home == "" {
		home = logx.Home()
	}
	userHome, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	roots := rmguard.TempRoots(userHome, os.Getenv("TMPDIR"))
	if err := rmguard.Check(args, cwd, os.Getenv(rmguard.DirEnv), userHome, roots); err != nil {
		logx.For("rmguard").Warn("rm blocked", "agent", name, "cwd", cwd, "args", strings.Join(args, " "), "why", err.Error())
		fmt.Fprintf(os.Stderr, "rm blocked by fleet: %v\nDelete only your own worktree or your own mktemp -d dir, by name. Anything else is the user's to run.\n", err)
		return exitCode(1)
	}
	realRm := rmguard.Real(os.Getenv("PATH"), browser.Dir(home))
	if realRm == "" {
		return errors.New("rm: not found on PATH")
	}
	cmd := exec.CommandContext(ctx, realRm, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitCode(ee.ExitCode())
		}
		return fmt.Errorf("rm: %w", err)
	}
	return nil
}

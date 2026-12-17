package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/sturlabragason/fleet/internal/keyring"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// cmdKeyringWait waits until the desktop keyring is unlocked, then replaces
// itself with the tool's argv (ADR-347). Fleet puts it in front of panes whose
// profile has the keyring capability (copilot).
func cmdKeyringWait(args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("usage: fleet keyring-wait -- <argv...>")
	}
	logx.Init()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	err := keyring.Wait(ctx, keyring.Unlocked, 2*time.Second, keyring.Timeout, os.Stdout)
	stop()
	if err != nil {
		return err
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return fmt.Errorf("keyring-wait: %w", err)
	}
	return sysx.Exec(path, args, os.Environ())
}

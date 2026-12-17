// Package keyring holds back a tool that keeps its sign-in in the desktop
// secret service (copilot) until that service is unlocked, so a pane that
// starts at login does not come up signed out (ADR-347).
package keyring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Busctl reads the secret service's lock state over the user's D-Bus.
// FLEET_BUSCTL=off starts tools without waiting.
var Busctl = companion.Register(companion.Spec{
	Name:    "busctl",
	Env:     []string{"FLEET_BUSCTL"},
	Feature: "wait for an unlocked keyring before copilot starts",
	Hint:    "ships with systemd",
})

// Hint is the one line a waiting pane shows once Timeout has passed.
const Hint = "fleet: the keyring is locked, so copilot can't read its sign-in. " +
	"Unlock it: log out and back in to the desktop (your login password unlocks it). Retrying…"

// Timeout is how long a pane waits quietly before it shows Hint.
const Timeout = 20 * time.Second

// Check reports whether the keyring is unlocked (or there is none to wait for).
type Check func(ctx context.Context) (bool, error)

// noService are busctl errors that mean no secret service will ever answer
// here (no session bus, nothing provides org.freedesktop.secrets, no default
// collection): the tool keeps its sign-in elsewhere, so there is nothing to
// wait for.
var noService = []string{
	"not provided by any .service files",
	"not activatable",
	"Failed to connect to bus",
	"does not exist",
	"No such object",
}

// Unlocked reads the Locked property of the secret service's default
// collection, which a tool's saved sign-in lives in.
func Unlocked(ctx context.Context) (bool, error) {
	if runtime.GOOS != "linux" {
		return true, nil
	}
	t, err := companion.Find(Busctl)
	if err != nil {
		return true, nil //nolint:nilerr // no busctl or off by config: start the tool without waiting
	}
	out, err := t.Run(ctx, companion.Opts{Timeout: 5 * time.Second}, "--user", "get-property",
		"org.freedesktop.secrets", "/org/freedesktop/secrets/aliases/default",
		"org.freedesktop.Secret.Collection", "Locked")
	if err != nil {
		for _, s := range noService {
			if strings.Contains(err.Error(), s) {
				return true, nil
			}
		}
		return false, fmt.Errorf("read keyring lock state: %w", err)
	}
	return parseLocked(string(out))
}

// parseLocked reads busctl's "b false" / "b true".
func parseLocked(out string) (bool, error) {
	switch strings.TrimSpace(out) {
	case "b false":
		return true, nil
	case "b true":
		return false, nil
	}
	return false, fmt.Errorf("keyring lock state: unexpected %q", strings.TrimSpace(out))
}

// Wait polls check every interval until it reports unlocked. Once timeout has
// passed it writes Hint to out, once, and keeps polling until ctx ends.
func Wait(ctx context.Context, check Check, every, timeout time.Duration, out io.Writer) error {
	log := logx.For("keyring")
	start := time.Now()
	warned := false
	var last error
	for {
		ok, err := check(ctx)
		if ok {
			if warned {
				fmt.Fprintln(out, "fleet: keyring unlocked, starting.")
			}
			return nil
		}
		if err != nil && (last == nil || err.Error() != last.Error()) {
			log.Info("keyring not ready", "err", err)
		}
		last = err
		if !warned && time.Since(start) >= timeout {
			fmt.Fprintln(out, Hint)
			log.Warn("keyring still locked; waiting", "after", timeout)
			warned = true
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("keyring wait stopped"), ctx.Err())
		case <-time.After(every):
		}
	}
}

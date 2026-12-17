package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/threads"
)

// TestMain keeps spawns hermetic: the playbook's repo-layer walk stops at the
// temp root, so no test reads the user's ~/.fleet/worker.md (ADR-62).
func TestMain(m *testing.M) {
	// The copy-command tests run this binary as `fleet clip-clean`.
	if len(os.Args) > 1 && os.Args[1] == "clip-clean" {
		if err := cmdClipClean(nil); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The lease tests' pre-commit hook runs this binary as `fleet lease check`.
	if len(os.Args) > 1 && os.Args[1] == "lease" {
		var code exitCode
		if err := cmdLease(os.Args[2:]); errors.As(err, &code) {
			os.Exit(int(code))
		} else if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	playbook.Ceiling = os.TempDir()
	fleet.WakeSettle = 0 // wakes typed at once in tests (ADR-93)
	fleet.NoTips = true  // the watcher tests compare wake lines exactly (ADR-259)
	// The day section's threads line would run the user's cass and task CLI (ADR-280).
	cliThrSnapshot = func(context.Context, string, time.Time) (threads.View, error) { return threads.View{}, nil }
	// The watcher's threads tidy runs them too; point both at nothing.
	os.Setenv("FLEET_TASK", "/nonexistent/task")
	os.Setenv("FLEET_CASS", "/nonexistent/cass")
	os.Exit(fleet.Hermetic(m))
}

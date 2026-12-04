package mcp

import (
	"context"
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
	playbook.Ceiling = os.TempDir()
	fleet.WakeSettle = 0 // wakes typed at once in tests (ADR-93)
	// The brief's threads line would run the user's cass and task CLI (ADR-280).
	thrSnapshot = func(context.Context, string, time.Time) (threads.View, error) { return threads.View{}, nil }
	os.Exit(fleet.Hermetic(m))
}

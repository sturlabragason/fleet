package fleet

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/runs"
)

// TestBurnSpawnGuard: fleet itself refuses a burn agent with no window end,
// one whose window has ended, and one the spawn queue would hold (ADR-190).
func TestBurnSpawnGuard(t *testing.T) {
	f := queueFleet(t, 1)
	if _, err := f.Spawn("a1", "cat", "", ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tests := []struct {
		name string
		card *board.Card
		want string
	}{
		{"burn-aaaaaaaa", nil, "no burn window end"},
		{"burn-bbbbbbbb", &board.Card{Goal: "g", BurnUntil: now.Add(-time.Minute)}, "burn window ended"},
		{"burn-cccccccc", &board.Card{Goal: "g", BurnUntil: now.Add(time.Hour)}, errBurnNoQueue.Error()},
	}
	for _, tt := range tests {
		_, err := f.SpawnWith(SpawnOpts{Card: tt.card}, tt.name, "cat", "", "burn")
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err %v, want %q", tt.name, err, tt.want)
		}
		if _, on := f.Store.Load().Agents[tt.name]; on {
			t.Errorf("%s left on the board", tt.name)
		}
	}
	recs, err := runs.Read(f.Home, time.Time{})
	if err != nil || len(recs) != len(tests) || recs[0].Exit != "refused" {
		t.Errorf("run ledger = %+v (%v), want one refused run per refusal", recs, err)
	}
	if _, err := f.SpawnWith(SpawnOpts{Card: tests[2].card}, "worker", "cat", "", "x"); errors.Is(err, errBurnNoQueue) {
		t.Error("a non-burn agent was refused the queue")
	}
}

// TestBurnWatchdog: the watchdog closes a burn agent whose window ended or
// that has none, and leaves live burns in their window, done burns and
// other agents alone. A queued one past its window is never started.
func TestBurnWatchdog(t *testing.T) {
	now := time.Now()
	past, future := &board.Card{BurnUntil: now.Add(-time.Second)}, &board.Card{BurnUntil: now.Add(time.Hour)}
	b := &board.Board{Agents: map[string]*board.Agent{
		"burn-11111111": {Name: "burn-11111111", Status: "queued", Card: past},
		"burn-22222222": {Name: "burn-22222222", Status: "working", Card: future},
		"burn-33333333": {Name: "burn-33333333", Status: "idle", Card: past, Report: &board.Report{State: "done"}},
		"burn-44444444": {Name: "burn-44444444", Status: "working"},
		"worker":        {Name: "worker", Status: "working"},
	}}
	got := burnExpired(b, now)
	if len(got) != 2 || got["burn-11111111"] == "" || got["burn-44444444"] == "" {
		t.Fatalf("expired = %v, want burn-11111111 and burn-44444444", got)
	}
	if burnWindowRefusal("burn-11111111", past, now) == nil {
		t.Error("a queued burn past its window may start")
	}
}

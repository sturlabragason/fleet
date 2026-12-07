package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// accountFleet is a Fleet with two cheap profiles on two accounts, acct-a
// capped at one agent, and no max_working.
func accountFleet(t *testing.T) *Fleet {
	t.Helper()
	home := t.TempDir()
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	prof := "[%s]\ncommand = \"sh\"\nargs = [\"-c\", \"cat\"]\npatterns = \"fake\"\nenv = { CAT_CONFIG_DIR = \"/x/.%s\" }\n"
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte(fmt.Sprintf(prof, "cat1", "acct-a")+fmt.Sprintf(prof, "cat2", "acct-b")), 0o644)
	cfg := filepath.Join(home, "config.toml")
	os.WriteFile(cfg, []byte("[defaults]\nmax_working = 0\n\n[account.acct-a]\nmax_agents = 1\n"), 0o644)
	t.Setenv("FLEET_CONFIG", cfg)
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	f.FreeMem = func() (uint64, error) { return 64 << 30, nil }
	return f
}

// A full account queues its spawns with the reason, another account still
// starts at once, and the drain skips the held account's queue (ADR-218).
func TestAccountGateQueues(t *testing.T) {
	f := accountFleet(t)
	if a, err := f.Spawn("a1", "cat1", "", ""); err != nil || a.Status == "queued" {
		t.Fatalf("a1: %v %+v", err, a)
	}
	a2, err := f.Spawn("a2", "cat1", "", "")
	if err != nil || a2.Status != "queued" || a2.LastLine != "account acct-a: 1/1 agents (max_agents)" {
		t.Fatalf("a2 not held for its account: %v %+v", err, a2)
	}
	if b, err := f.Spawn("b1", "cat2", "", ""); err != nil || b.Status == "queued" {
		t.Fatalf("b1 waited behind another account's queue: %v %+v", err, b)
	}
	if _, held := f.AccountHeld("cat2"); held {
		t.Error("acct-b held")
	}
	if p, note := f.SteerProfile("cat1", []string{"nope", "cat2"}); p != "cat2" || !strings.Contains(note, "steered from cat1 to cat2: account acct-a: 1/1") {
		t.Errorf("steer: %q %q", p, note)
	}
	if p, note := f.SteerProfile("cat2", []string{"cat1"}); p != "cat2" || note != "" {
		t.Errorf("steered off a free account: %q %q", p, note)
	}
	// The drain: a2 (acct-a, older) is held; q (acct-b) starts.
	now := time.Now()
	var got *board.Agent
	f.Store.Update(func(b *board.Board) error {
		b.Agents["q"] = &board.Agent{Name: "q", Profile: "cat2", Status: "queued", Created: now}
		got = f.claimQueued(b, now, false, slots{}, f.capacityGate(now))
		return nil
	})
	if got == nil || got.Name != "q" {
		t.Fatalf("claimed %+v, want q", got)
	}
}

func TestLimitStatus(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 27, 22, 0, 0, 0, time.UTC)
	until := now.Add(time.Hour)
	tests := []struct {
		name      string
		until     time.Time
		next      string
		at        time.Time
		want      string
		keep      bool // LimitUntil kept
		resumeDue bool
	}{
		{"no limit", time.Time{}, "idle", now, "idle", false, false},
		{"idle before reset", until, "idle", now, "limited", true, false},
		{"error before reset", until, "error", now, "limited", true, false},
		{"working before reset", until, "working", now, "working", true, false},
		{"waiting stays waiting", until, "waiting", now, "waiting", true, false},
		{"in the grace", until, "idle", until.Add(time.Minute), "limited", true, false},
		{"stopped after grace", until, "idle", until.Add(3 * time.Minute), "idle", true, true},
		{"resumed itself", until, "working", until.Add(time.Second), "working", false, false}, // LimitResumed keeps the reset
		{"too old to resume", until, "idle", until.Add(13 * time.Hour), "idle", true, false},
	}
	for _, tc := range tests {
		a := &board.Agent{LimitUntil: tc.until}
		got := limitStatus(a, tc.next, tc.at)
		if got != tc.want || !a.LimitUntil.IsZero() != tc.keep || dueResume(a, got, tc.at) != tc.resumeDue {
			t.Errorf("%s: %s until %v due %v", tc.name, got, a.LimitUntil, dueResume(a, got, tc.at))
		}
		if got == "limited" && a.LastLine != "limited until 23:00" {
			t.Errorf("%s: line %q", tc.name, a.LastLine)
		}
	}
	a := &board.Agent{LimitUntil: until, LimitResumed: until}
	if dueResume(a, "idle", until.Add(time.Hour)) {
		t.Error("second continue for one reset")
	}
}

// A limited account is recorded for every process, its admiral hears once
// per episode, and the gate holds it after its agents close.
func TestTellLimitsOnce(t *testing.T) {
	f := accountFleet(t)
	now := time.Now()
	until := now.Add(time.Hour)
	as := []*board.Agent{{Name: "x", Profile: "cat2", LimitUntil: until}, {Name: "y", Profile: "cat2", LimitUntil: until}}
	f.tellLimits(as, now)
	f.tellLimits(as, now.Add(time.Second))
	ms := f.Mail().Peek(mail.Admiral)
	if len(ms) != 1 || !strings.Contains(ms[0].Text, "account acct-b hit its usage limit; resets "+until.Format("15:04")+". Limited: x, y.") {
		t.Fatalf("admiral told %d times: %+v", len(ms), ms)
	}
	if e := capacity.Load(f.Home).Limited["acct-b"]; !e.Until.Equal(until) {
		t.Errorf("state %+v", e)
	}
	if why, held := f.AccountHeld("cat2"); !held || why != "account acct-b: limited until "+until.Format("15:04") {
		t.Errorf("held %q %v", why, held)
	}
	if l := f.AccountLines(); len(l) != 2 || !strings.Contains(l[1], "account acct-b: 0 agents, limited until") {
		t.Errorf("lines %q", l)
	}
}

// A notice left on screen past its reset is not a new limit the next day.
func TestScreenLimitStale(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("x", 0)
	text := "You've hit your 5-hour limit · resets 11:30pm\n> "
	claude := tools.Profile{Patterns: tools.FamilyClaude}
	hit := time.Date(2026, 11, 27, 20, 0, 0, 0, loc)
	reset := time.Date(2026, 11, 27, 23, 30, 0, 0, loc)
	tests := []struct {
		name    string
		resumed time.Time
		now     time.Time
		want    time.Time
	}{
		{"fresh notice", time.Time{}, hit, reset},
		{"next day, same notice", reset, reset.Add(19 * time.Hour), time.Time{}},
		{"beyond one window", time.Time{}, reset.Add(12 * time.Hour), time.Time{}},
	}
	for _, tc := range tests {
		a := &board.Agent{LimitResumed: tc.resumed}
		screenLimit(a, claude, text, tc.now)
		if !a.LimitUntil.Equal(tc.want) {
			t.Errorf("%s: until %v, want %v", tc.name, a.LimitUntil, tc.want)
		}
	}
}

// Without max_working, a starting agent doesn't make a spawn on a free
// account wait.
func TestAccountGateNoFIFOWithoutCap(t *testing.T) {
	f := accountFleet(t)
	f.Store.Update(func(b *board.Board) error {
		b.Agents["s"] = &board.Agent{Name: "s", Profile: "cat1", Status: "starting", Created: time.Now()}
		return nil
	})
	if b, err := f.Spawn("b1", "cat2", "", ""); err != nil || b.Status == "queued" {
		t.Fatalf("b1 queued behind a starting agent: %v %+v", err, b)
	}
}

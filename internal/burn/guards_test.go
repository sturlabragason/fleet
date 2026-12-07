package burn

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/runs"
)

// TestPlanGuards covers the planner's burn guards (ADR-190) one at a time
// against an input that would otherwise spawn.
func TestPlanGuards(t *testing.T) {
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	reset := now.Add(3 * time.Hour)
	task := Task{UUID: "abcdef12-0000-0000-0000-000000000000", Description: "t", Effort: "light"}
	base := func() PlanInput {
		cfg := prefs.DefaultBurn()
		cfg.Profiles = []string{"claude-x"}
		cfg.ReservePct = 15
		cfg.WrapUpBefore = 30 * time.Minute
		return PlanInput{
			Now: now, Config: cfg, DefaultDir: "/tmp/repo",
			Quotas: []Quota{{Profile: "claude-x", Reader: "ai-usagebar", Available: true, Windows: []Window{
				{Kind: "5h", RemainingPct: 100},
				{Kind: "weekly", RemainingPct: 60, ResetAt: reset},
			}}},
			Tasks: []Task{task},
		}
	}
	tests := []struct {
		name   string
		mutate func(*PlanInput)
		skip   string // "" = spawns
		kills  int
	}{
		{"spawns at max effort until the reset", func(*PlanInput) {}, "", 0},
		{"window gate: weekly reset beyond the lead-up", func(in *PlanInput) {
			in.Quotas[0].Windows[1].ResetAt = now.Add(10 * time.Hour)
		}, "outside burn window", 0},
		{"quota floor: 5h window at the reserve closes running burns", func(in *PlanInput) {
			in.Quotas[0].Windows[0].RemainingPct = 9
			in.Active = []ActiveAgent{{Name: "burn-99999999", Profile: "claude-x", Working: true, Live: true}}
		}, "at or below reserve (5h", 1},
		{"quota floor: weekly at the reserve", func(in *PlanInput) {
			in.Quotas[0].Windows[1].RemainingPct = 15
		}, "at or below reserve (weekly", 0},
		{"quota floor ignores a 5h window that already reset", func(in *PlanInput) {
			in.Quotas[0].Windows[0] = Window{Kind: "5h", RemainingPct: 9, ResetAt: now.Add(-time.Minute)}
		}, "", 0},
		{"user's work: non-burn agent working on the profile", func(in *PlanInput) {
			in.Active = []ActiveAgent{{Name: "worker", Profile: "claude-x", Working: true, Live: true}}
		}, "profile in use by worker", 0},
		{"user's work: non-burn agent idle for less than idle_before", func(in *PlanInput) {
			in.Active = []ActiveAgent{{Name: "worker", Profile: "claude-x", Live: true, Since: now.Add(-10 * time.Minute)}}
		}, "profile in use by worker", 0},
		{"user's work: non-burn run closed within idle_before", func(in *PlanInput) {
			in.Runs = []runs.Record{{Name: "worker", Profile: "claude-x", Closed: now.Add(-20 * time.Minute)}}
		}, "profile used by worker", 0},
		{"user's work: account used in its current 5h window", func(in *PlanInput) {
			in.Quotas[0].Windows[0] = Window{Kind: "5h", RemainingPct: 70, ResetAt: now.Add(2 * time.Hour)}
		}, "account used in its current 5h window", 0},
		{"one burn run per window: ledger has one since the window opened", func(in *PlanInput) {
			in.Runs = []runs.Record{{Name: "burn-77777777", Profile: "claude-x", Created: now.Add(-30 * time.Minute), Closed: now.Add(-25 * time.Minute)}}
		}, "already burned this window", 0},
		{"one burn run per window: a queued or closed burn on the board", func(in *PlanInput) {
			in.Active = []ActiveAgent{{Name: "burn-77777777", Profile: "claude-x", Created: now.Add(-30 * time.Minute)}}
		}, "already burned this window", 0},
		{"never respawn: the task's burn ran before with 0 calls", func(in *PlanInput) {
			in.Runs = []runs.Record{{Name: task.AgentName(), Profile: "claude-x", Created: now.AddDate(0, 0, -8), Closed: now.AddDate(0, 0, -8), Exit: "closed"}}
		}, "no pending +burn tasks", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			tt.mutate(&in)
			pp := Plan(in).Profiles[0]
			if len(pp.Kills) != tt.kills {
				t.Errorf("kills = %+v, want %d", pp.Kills, tt.kills)
			}
			if tt.skip != "" {
				if len(pp.PlannedSpawns) != 0 || !strings.Contains(pp.SkipReason, tt.skip) {
					t.Fatalf("skip %q, spawns %d; want skip %q", pp.SkipReason, len(pp.PlannedSpawns), tt.skip)
				}
				return
			}
			if len(pp.PlannedSpawns) != 1 {
				t.Fatalf("spawns %d (skip %q), want 1", len(pp.PlannedSpawns), pp.SkipReason)
			}
			sp := pp.PlannedSpawns[0]
			if sp.Effort != "pro" || !slices.Equal(sp.Args, []string{"--effort", "max"}) || !sp.Until.Equal(reset) {
				t.Errorf("spawn = effort %q args %v until %v; want pro, --effort max, %v", sp.Effort, sp.Args, sp.Until, reset)
			}
		})
	}
}

package burn

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
)

func tick(at time.Time, dry bool, left float64, reset time.Time, agents ...string) TickResult {
	pp := ProfilePlan{Profile: "pi", Window: &Window{RemainingPct: left, ResetAt: reset}}
	for _, a := range agents {
		pp.PlannedSpawns = append(pp.PlannedSpawns, SpawnPlan{Agent: a, Profile: "pi", Spawned: !dry})
	}
	return TickResult{At: at, DryRun: dry, Profiles: []ProfilePlan{pp}}
}

func TestSpansAndQuota(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	reset := t0.Add(17 * time.Hour)
	ticks := []TickResult{
		tick(t0.Add(-time.Hour), true, 50, reset, "burn-dry"), // dry run: plans only
		tick(t0, false, 40, reset, "burn-a"),
		tick(t0.Add(30*time.Minute), false, 35, reset.Add(300*time.Millisecond), "burn-b"),
		tick(t0.Add(time.Hour), false, 30, reset),
		tick(t0.Add(90*time.Minute), false, 20, reset),
		tick(t0.Add(5*time.Hour), false, 90, reset.Add(7*24*time.Hour), "burn-c"), // past SpanGap: a new window
	}
	spans := Spans(ticks)
	if len(spans) != 2 || len(spans[0].Spawns) != 2 || len(spans[1].Spawns) != 1 {
		t.Fatalf("spans = %+v, want 2 windows of 2 and 1 spawns", spans)
	}
	if !spans[0].End.Equal(t0.Add(30 * time.Minute)) {
		t.Errorf("first window ends %v, want its last spawning tick", spans[0].End)
	}
	// The agents finished at 00:40: the reading is the first tick after, and
	// a reset time a few milliseconds off is not a reset.
	q := QuotaUses(ticks, spans[0], t0.Add(40*time.Minute))
	if len(q) != 1 || q[0].Start != 40 || !q[0].HasEnd || q[0].End != 30 || q[0].Reset {
		t.Errorf("quota = %+v, want 40 -> 30 without a reset", q)
	}
}

func TestReportBriefMeetsPageFormat(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 0, 0, 0, 0, time.Local)
	sp := func(agent string) Spawn {
		return Spawn{At: t0, SpawnPlan: SpawnPlan{Agent: agent, Profile: "pi", Task: Task{Description: strings.Repeat("long task text ", 30)}}}
	}
	r := Report{
		Spans: []Span{{Start: t0, End: t0}},
		Now:   t0.Add(time.Hour),
		Outcomes: []Outcome{
			{Spawn: sp("burn-a"), State: "done", Report: "done: fixed it, see [2]\nmore", Branch: "fleet/burn-a", Ahead: 2, Merged: true},
			{Spawn: sp("burn-b"), State: "question", Report: "question: " + strings.Repeat("which way? ", 40), Branch: "fleet/burn-b"},
			{Spawn: sp("burn-c"), State: "done", Branch: "fleet/burn-c", Ahead: 1},
			{Spawn: sp("burn-d"), State: "blocked", Report: "blocked: no", Retried: t0.Add(time.Hour)},
		},
		Quota: []QuotaUse{{Profile: "pi", Start: 40, End: 30, HasEnd: true}},
	}
	ran, merged, waiting, _ := r.Counts()
	if ran != 4 || merged != 1 || waiting != 2 {
		t.Errorf("counts = %d ran, %d merged, %d waiting; want 4, 1, 2 (a retried task waits on nobody)", ran, merged, waiting)
	}
	b := r.Brief()
	if p := page.Check(b); len(p) > 0 {
		t.Fatalf("brief fails the page format:\n%s", strings.Join(p, "\n"))
	}
	if b.Page != "burn-report-"+t0.Format("20060102-1504") || len(b.Status) != 2 {
		t.Errorf("page %q with %d status rows, want the window's name and 2 rows", b.Page, len(b.Status))
	}
}

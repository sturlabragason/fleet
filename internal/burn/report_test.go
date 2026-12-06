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

// A spawn that fails is listed in the window it falls inside, but neither
// opens nor extends one: a profile that fails every tick held its window
// open for days.
func TestSpansFailedSpawns(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)
	fail := func(at time.Time, agent string) TickResult {
		return TickResult{At: at, Profiles: []ProfilePlan{{Profile: "agy", PlannedSpawns: []SpawnPlan{{Agent: agent, Profile: "agy", Error: "bad model"}}}}}
	}
	ticks := []TickResult{
		fail(t0.Add(-30*time.Minute), "burn-x"), // before any window: dropped
		tick(t0, false, 40, time.Time{}, "burn-a"),
		fail(t0.Add(30*time.Minute), "burn-x"), // inside the window
		tick(t0.Add(time.Hour), false, 30, time.Time{}, "burn-b"),
	}
	for i := range 20 { // failing every half hour after the last start
		ticks = append(ticks, fail(t0.Add(time.Duration(90+30*i)*time.Minute), "burn-x"))
	}
	spans := Spans(ticks)
	if len(spans) != 1 || len(spans[0].Spawns) != 3 || !spans[0].End.Equal(t0.Add(time.Hour)) {
		t.Fatalf("spans = %+v, want one window ending at its last start with 3 spawns", spans)
	}
	if len(Spans(ticks[:1])) != 0 {
		t.Error("a tick whose spawns all failed opened a window")
	}
}

func TestReportBriefMeetsPageFormat(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 0, 0, 0, 0, time.Local)
	sp := func(agent string) Spawn {
		return Spawn{At: t0, SpawnPlan: SpawnPlan{Agent: agent, Profile: "pi", Task: Task{Description: strings.Repeat("long task text ", 30)}}}
	}
	r := Report{
		Span: Span{Start: t0, End: t0},
		Now:  t0.Add(time.Hour),
		Outcomes: []Outcome{
			{Spawn: sp("burn-a"), State: "done", Report: "done: fixed it, see [2]\nmore", Branch: "fleet/burn-a", Ahead: 2, Merged: true},
			{Spawn: sp("burn-b"), State: "question", Report: "question: " + strings.Repeat("which way? ", 40), Branch: "fleet/burn-b"},
			{Spawn: sp("burn-c"), State: "done", Branch: "fleet/burn-c", Ahead: 1},
			{Spawn: sp("burn-d"), State: "blocked", Report: "blocked: no", Retried: t0.Add(time.Hour)},
		},
		Quota: []QuotaUse{{Profile: "pi", Start: 40, End: 30, HasEnd: true}},
	}
	r.Outcomes = append(r.Outcomes, Outcome{Spawn: Spawn{At: t0, SpawnPlan: SpawnPlan{Agent: "burn-e", Profile: "pi", Error: "no such model"}}, State: "not started"})
	if c := r.Counts(); c != (Tally{Ran: 4, Merged: 1, Waiting: 3, Failed: 1}) {
		t.Errorf("counts = %+v; want 4 ran, 1 merged, 3 waiting, 1 failed (a retried task waits on nobody)", c)
	}
	b := r.Brief()
	if p := page.Check(b); len(p) > 0 {
		t.Fatalf("brief fails the page format:\n%s", strings.Join(p, "\n"))
	}
	if b.Page != "burn-report-"+t0.Format("20060102-1504") || len(b.Status) != 3 {
		t.Errorf("page %q with %d status rows, want the window's name and 3 rows", b.Page, len(b.Status))
	}
}

func TestReviewBriefMeetsPageFormat(t *testing.T) {
	now := time.Date(2026, 12, 6, 6, 30, 0, 0, time.Local)
	for _, branches := range [][]BranchSummary{nil, {
		{Repo: "fleet", Branch: "fleet/burn-11111111", Commits: 2, Subject: "abc1234 feat: add parser tests [2] " + strings.Repeat("word ", 40), Stat: " a.go | 20 +\n 1 file changed, 20 insertions(+)"},
	}} {
		b := ReviewBrief(now, branches)
		if p := page.Check(b); len(p) > 0 {
			t.Fatalf("%d branches: brief fails the page format:\n%s", len(branches), strings.Join(p, "\n"))
		}
		if len(b.Status) != max(len(branches), 1) {
			t.Errorf("%d branches: %d status rows", len(branches), len(b.Status))
		}
	}
}

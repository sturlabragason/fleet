package board

import (
	"testing"
	"time"
)

func TestParseProgress(t *testing.T) {
	now := time.Date(2026, 12, 1, 13, 0, 0, 0, time.Local)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.Local) }
	tests := []struct {
		name, text string
		pct        int
		eta        time.Time
		ok         bool
	}{
		{"clock", "progress: 40% eta 13:15", 40, at(13, 15), true},
		{"tilde", "Progress: 40% ~13:15", 40, at(13, 15), true},
		{"minutes", "progress: 5% eta 25m", 5, now.Add(25 * time.Minute), true},
		{"hours", "progress: 5% eta 2h", 5, now.Add(2 * time.Hour), true},
		{"no eta", "progress: 70%", 70, time.Time{}, true},
		{"detail line", "tests green\n- progress: 90% eta 13:20", 90, at(13, 20), true},
		{"past midnight", "progress: 80% eta 00:30", 80, at(24, 30), true},
		{"over 100", "progress: 140%", 100, time.Time{}, true},
		{"prose", "made progress: 40% of the tests pass now", 0, time.Time{}, false},
		{"none", "shipped it", 0, time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, ok := ParseProgress(tt.text, now)
			if ok != tt.ok || p.Pct != tt.pct || !p.ETA.Equal(tt.eta) {
				t.Fatalf("got %+v %v, want %d %v %v", p, ok, tt.pct, tt.eta, tt.ok)
			}
		})
	}
	if !OnlyProgress(" progress: 40% eta 13:15\n") || OnlyProgress("halfway\nprogress: 40%") {
		t.Fatal("OnlyProgress")
	}
}

func TestBarAt(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	est := &Estimate{P50: 20, P90: 40}
	tests := []struct {
		name string
		a    Agent
		now  time.Time
		want string
	}{
		{"self-report", Agent{Created: start, Status: "working", Progress: &Progress{Pct: 40, ETA: start.Add(75 * time.Minute), At: start.Add(time.Minute)}}, start.Add(5 * time.Minute), "▓▓▓▓░░░░░░ 40% ~13:15"},
		{"guess before p50", Agent{Created: start, Status: "working", Estimate: est}, start.Add(10 * time.Minute), "▒▒▒░░░░░░░ ≈30% ~12:20"},
		{"guess before p90", Agent{Created: start, Status: "working", Estimate: est}, start.Add(30 * time.Minute), "▒▒▒▒▒▒▒░░░ ≈75% ~12:40"},
		{"guess past p90", Agent{Created: start, Status: "working", Estimate: est}, start.Add(3 * time.Hour), "▒▒▒▒▒▒▒▒▒░ ≈95%"},
		{"old task's progress", Agent{Created: start, Status: "working", Estimate: est, Progress: &Progress{Pct: 90, At: start.Add(-time.Hour)}}, start.Add(10 * time.Minute), "▒▒▒░░░░░░░ ≈30% ~12:20"},
		{"a nudge keeps the task", Agent{Created: start, PromptAt: start.Add(9 * time.Minute), Status: "working", Progress: &Progress{Pct: 40, At: start.Add(time.Minute)}}, start.Add(10 * time.Minute), "▓▓▓▓░░░░░░ 40%"},
		{"next task after a done", Agent{Created: start, TaskAt: start.Add(20 * time.Minute), Status: "working", Estimate: est, Report: &Report{State: "done", At: start.Add(10 * time.Minute)}}, start.Add(30 * time.Minute), "▒▒▒░░░░░░░ ≈30% ~12:40"},
		{"done", Agent{Created: start, Report: &Report{State: "done", At: start.Add(time.Minute)}}, start.Add(5 * time.Minute), "▓▓▓▓▓▓▓▓▓▓ 100% done"},
		{"question", Agent{Created: start, Status: "idle", Progress: &Progress{Pct: 50, At: start}, Report: &Report{State: "question", At: start.Add(time.Minute)}}, start.Add(5 * time.Minute), "▓▓▓▓▓░░░░░ 50% question"},
		{"queued", Agent{Created: start, Status: "queued", Estimate: est}, start.Add(5 * time.Minute), ""},
		{"nothing known", Agent{Created: start, Status: "working"}, start.Add(5 * time.Minute), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.BarAt(tt.now).String(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBarsRollsUpSquad(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	now := start.Add(10 * time.Minute)
	as := []*Agent{
		{Name: "lead", Leader: true, Created: start, Status: "working"},
		{Name: "m1", LeadBy: "lead", Created: start, Report: &Report{State: "done", At: now}},
		{Name: "m2", LeadBy: "lead", Created: start, Status: "working", Progress: &Progress{Pct: 20, ETA: start.Add(time.Hour), At: now}},
		{Name: "solo", Created: start, Status: "working"},
	}
	bars := Bars(as, now)
	if got, want := bars["lead"].String(), "▓▓▓▓▓▓░░░░ Σ60% ~13:00"; got != want {
		t.Fatalf("leader: got %q, want %q", got, want)
	}
	as[0].Report = &Report{State: "question", At: now}
	if got := Bars(as, now)["lead"]; got.State != "question" || !got.Squad {
		t.Fatalf("the leader's own question must show on its roll-up: %+v", got)
	}
	if bars["solo"].Known {
		t.Fatalf("solo: %+v", bars["solo"])
	}
	if r := Rollup([]Bar{{Known: true, Pct: 100, State: "done"}, {}}); r.Pct != 50 || !r.Guess || r.State != "" {
		t.Fatalf("an unstarted part counts as a guessed 0%%: %+v", r)
	}
	if r := Rollup([]Bar{{Known: true, Pct: 10, State: "question"}, {Known: true, Pct: 30, State: "blocked"}}); r.State != "blocked" {
		t.Fatalf("blocked wins: %+v", r)
	}
}

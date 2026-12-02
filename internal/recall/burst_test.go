package recall

import (
	"strings"
	"testing"
	"time"
)

func TestBurst(t *testing.T) {
	home := fleetHome(t)
	start := time.Date(2026, 11, 12, 21, 0, 0, 0, time.Local)
	end := time.Date(2026, 11, 13, 9, 5, 0, 0, time.Local)
	ask := time.Date(2026, 11, 13, 8, 0, 0, 0, time.Local)
	bd := Board{
		Dirs:    map[string]string{"survey": "/src/ai-fleet.wt/survey", "other": "/src/shop"},
		Created: map[string]time.Time{"survey": start.Add(10 * time.Minute), "old": start.Add(-time.Hour)},
	}
	for _, tc := range []struct {
		name, answered string
		open           bool
	}{
		{"ask still open", "## Answered (0)\nnothing\n1 still open", true},
		{"ask answered", "## Answered (1)\n- 08:00 other question: which palette?", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bd.Agents = []Agent{{Name: "other", Open: tc.open, ReportAt: ask.Add(3 * time.Millisecond), ReportState: "question"}}
			out := Burst(BurstOpts{Home: home, Start: start, End: end, Board: bd})
			for _, want := range []string{
				"burst 12h05m (21:00 → 09:05) · 1 landed, ",
				"## Landed (1)\nai-fleet (1)\n  Thu 21:42 survey: memory survey published",
				tc.answered,
				"## Spawned (1)\n- Thu 21:10 survey (ai-fleet)",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "old") {
				t.Errorf("an agent spawned before the burst is listed:\n%s", out)
			}
		})
	}
}

func TestElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{-time.Second: "0s", 45 * time.Second: "45s", 23 * time.Minute: "23m", 65 * time.Minute: "1h05m"} {
		if got := Elapsed(d); got != want {
			t.Errorf("Elapsed(%v) = %q, want %q", d, got, want)
		}
	}
}

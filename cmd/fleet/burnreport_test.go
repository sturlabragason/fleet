package main

import (
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/burn"
)

func TestWindowClosed(t *testing.T) {
	end := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	s := burn.Span{Start: end.Add(-time.Hour), End: end}
	idle := burn.Report{Outcomes: []burn.Outcome{{}}}
	busy := burn.Report{Outcomes: []burn.Outcome{{Working: true}}}
	for _, c := range []struct {
		name  string
		rep   burn.Report
		after time.Duration
		want  bool
	}{
		{"within SpanGap a spawn could still extend it", idle, burn.SpanGap, false},
		{"past SpanGap and idle", idle, burn.SpanGap + time.Minute, true},
		{"past SpanGap but an agent works", busy, burn.SpanGap + time.Minute, false},
		{"SpanStale old though an agent works", busy, burn.SpanStale, true},
	} {
		if got := windowClosed(c.rep, s, end.Add(c.after)); got != c.want {
			t.Errorf("%s: windowClosed = %v, want %v", c.name, got, c.want)
		}
	}
}

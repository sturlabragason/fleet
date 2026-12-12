package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/capacity"
)

func TestUsageRows(t *testing.T) {
	now := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	meters := map[string]capacity.Meter{
		"claude-personal": {At: now, Windows: []capacity.Window{{Kind: "5h", Used: 25}, {Kind: "weekly", Used: 61}}},
		"agy": {At: now.Add(-2 * time.Hour), Windows: []capacity.Window{
			{Group: "Gemini Models", Kind: "weekly", Used: 2},
			{Group: "Claude and GPT models", Kind: "weekly", Used: 17},
			{Group: "Claude and GPT models", Kind: "5h", Used: 0},
		}},
		"pi":      {At: now, Windows: []capacity.Window{{Kind: "weekly", Used: 3}}},
		"copilot": {At: now, Windows: []capacity.Window{{Kind: "month", Used: 34}}},
	}
	rows := usageRows(meters, now)
	want := []struct {
		label      string
		hour, week float64
		month      bool
		stale      bool
	}{
		{"agy claude+gpt", 0, 17, false, true},
		{"agy gemini", -1, 2, false, true},
		{"claude-personal", 25, 61, false, false},
		{"copilot", -1, 34, true, false},
		{"pi", -1, 3, false, false},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i, w := range want {
		r := rows[i]
		if r.label != w.label || r.hour != w.hour || r.week != w.week || r.month != w.month || r.stale != w.stale {
			t.Errorf("row %d = %+v, want %+v", i, r, w)
		}
	}
}

func TestRibbon(t *testing.T) {
	tests := []struct {
		name  string
		m     meterRow
		width int
		want  string
	}{
		{"wide", meterRow{label: "claude-personal", hour: 25, week: 61}, 30, " claude-personal        25·61 "},
		{"no 5h", meterRow{label: "pi", hour: -1, week: 3}, 20, " pi             —·3 "},
		{"clipped", meterRow{label: "claude-sturlabragason", hour: 100, week: 72}, 20, " claude-stu… 100·72 "},
		{"month", meterRow{label: "copilot", hour: -1, week: 34, month: true}, 20, " copilot      —·34m "},
		{"folded", meterRow{label: "claude-personal", hour: 90, week: 10}, 3, "   "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ansi.Strip(ribbon(tt.m, tt.width))
			if got != tt.want || ansi.StringWidth(got) != tt.width {
				t.Errorf("ribbon = %q (%d cells), want %q", got, ansi.StringWidth(got), tt.want)
			}
		})
	}
	if !strings.Contains(renderOrEmpty(t), "no usage read yet") {
		t.Error("empty home: no hint")
	}
}

func renderOrEmpty(t *testing.T) string {
	t.Helper()
	out, err := renderUsage(t.Context(), Req{Home: t.TempDir(), Now: time.Now(), Width: 30})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

package fleet

import (
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/burn"
)

func TestMeterOf(t *testing.T) {
	now := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	reset := now.Add(2 * time.Hour)
	tests := []struct {
		name   string
		q      burn.Quota
		ok     bool
		kinds  []string
		used0  float64
		group0 string
	}{
		{"unavailable", burn.Quota{Available: false, Windows: []burn.Window{{Kind: "5h", RemainingPct: 50}}}, false, nil, 0, ""},
		{"daily only", burn.Quota{Available: true, Windows: []burn.Window{{Kind: "daily", RemainingPct: 50}}}, false, nil, 0, ""},
		{"agy groups", burn.Quota{Available: true, Windows: []burn.Window{
			{Group: "Gemini Models", Kind: "weekly", RemainingPct: 98},
			{Group: "Gemini Models", Kind: "5h", RemainingPct: 100, ResetAt: reset},
			{Kind: "other", RemainingPct: 1},
		}}, true, []string{"weekly", "5h"}, 2, "Gemini Models"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ok := meterOf(tt.q, now)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if !ok {
				return
			}
			if len(m.Windows) != len(tt.kinds) || !m.At.Equal(now) {
				t.Fatalf("meter = %+v", m)
			}
			for i, k := range tt.kinds {
				if m.Windows[i].Kind != k {
					t.Errorf("window %d kind %q, want %q", i, m.Windows[i].Kind, k)
				}
			}
			if m.Windows[0].Used != tt.used0 || m.Windows[0].Group != tt.group0 {
				t.Errorf("window 0 = %+v", m.Windows[0])
			}
		})
	}
}

package fleet

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
)

func TestQuotaStopped(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte("[burn]\ndry_run = false\nprofiles = [\"agy\"]\n[burn.agy]\ngroup = [\"gemini\", \"claude\"]\ngroup_models = { claude = \"claude-opus-5-5\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", cfg)
	f := &Fleet{Home: home}
	now := time.Date(2026, 12, 6, 20, 1, 0, 0, time.UTC)
	notice := "⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 4h30m24s."
	tests := []struct {
		name, agent, profile, prev, next, line string
		ok, burnAgent                          bool
	}{
		{"burn agent", "burn-705d07fa", "agy", "working", "idle", notice, true, true},
		{"other agent on the profile", "docs", "agy", "working", "idle", notice, true, false},
		{"profile not burned", "burn-705d07fa", "claude", "working", "idle", notice, false, false},
		{"prose about it", "burn-705d07fa", "agy", "working", "idle", "Fixed the quota reached hold.", false, false},
		{"no transition", "burn-705d07fa", "agy", "idle", "idle", notice, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &board.Agent{Name: tt.agent, Profile: tt.profile, Model: "claude-opus-5-5", LastLine: tt.line}
			q, ok := f.quotaStopped(a, tt.prev, tt.next, now)
			if ok != tt.ok || q.burnAgent != tt.burnAgent {
				t.Fatalf("quotaStopped = %v (burn agent %v), want %v (%v)", ok, q.burnAgent, tt.ok, tt.burnAgent)
			}
			if a.NoReportTold.Equal(now) != tt.burnAgent {
				t.Fatalf("NoReportTold = %v; the wake must be held back only for a burn agent", a.NoReportTold)
			}
			if !ok {
				return
			}
			if q.key != "agy/claude" || !q.hold.Until.Equal(now.Add(4*time.Hour+30*time.Minute+24*time.Second)) {
				t.Fatalf("hold %s until %v", q.key, q.hold.Until)
			}
			q.burnAgent = false // closing needs a pane; the hold is what is checked here
			f.stopForQuota(q)
			if _, held := burn.ReadHolds(home, now)["agy/claude"]; !held {
				t.Fatal("hold not saved")
			}
		})
	}
}

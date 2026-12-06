package burn

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/prefs"
)

func TestParseQuotaReached(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 31, 0, 0, time.UTC)
	tests := []struct {
		name   string
		screen string
		until  time.Duration
		reason string
		ok     bool
	}{
		{"agy notice", "> task\n⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 4h55m54s.\n> ",
			4*time.Hour + 55*time.Minute + 54*time.Second, "Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 4h55m54s", true},
		{"wrapped across lines", "⚠ Third-party quota reached. Please switch\nto Gemini models. Resets in\n2d 3h", 51 * time.Hour, "Third-party quota reached. Please switch to Gemini models. Resets in 2d 3h", true},
		{"no reset stated", "Quota reached.", time.Hour, "Quota reached", true},
		{"no notice", "all tests passed\n> ", 0, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			until, reason, ok := ParseQuotaReached(tt.screen, now)
			if ok != tt.ok || reason != tt.reason || (ok && !until.Equal(now.Add(tt.until))) {
				t.Fatalf("got %v %q %v, want %v %q %v", until.Sub(now), reason, ok, tt.until, tt.reason, tt.ok)
			}
		})
	}
}

func TestGroupOf(t *testing.T) {
	pcfg := prefs.BurnProfile{Groups: []string{"gemini", "claude"}, GroupModels: map[string]string{"claude": "claude-opus-5-5"}}
	for model, want := range map[string]string{"claude-opus-5-5": "claude", "": "gemini", "gemini-pro": "gemini"} {
		if got := GroupOf(model, pcfg); got != want {
			t.Errorf("GroupOf(%q) = %q, want %q", model, got, want)
		}
	}
	if got := GroupOf("x", prefs.BurnProfile{}); got != "" {
		t.Errorf("no groups: got %q", got)
	}
}

func TestPlanSkipsHeldGroup(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 31, 0, 0, time.UTC)
	quota := Quota{Profile: "agy", Reader: "agy", Available: true, Windows: []Window{
		{Group: "Gemini Models", Kind: "weekly", RemainingPct: 90, ResetAt: now.Add(5 * time.Hour)},
		{Group: "Claude and GPT models", Kind: "weekly", RemainingPct: 83, ResetAt: now.Add(5 * time.Hour)},
	}}
	cfg := prefs.DefaultBurn()
	cfg.PerProfile["agy"] = prefs.BurnProfile{
		ReservePct: -1, MaxPerTick: 1, Window: 18 * time.Hour,
		Groups:      []string{"gemini", "claude"},
		GroupModels: map[string]string{"claude": "claude-opus-5-5"},
	}
	tasks := []Task{{UUID: "11111111-a", Description: "a"}, {UUID: "22222222-b", Description: "b"}}
	in := PlanInput{Now: now, Config: cfg, Quotas: []Quota{quota}, Tasks: tasks,
		Holds: Holds{HoldKey("agy", "claude"): {Until: now.Add(4 * time.Hour), Reason: "Third-party quota reached"}}}

	res := Plan(in)
	gem, cl := res.Profiles[0], res.Profiles[1]
	if len(gem.PlannedSpawns) != 1 {
		t.Fatalf("gemini spawns = %d, want 1 (%s)", len(gem.PlannedSpawns), gem.SkipReason)
	}
	if len(cl.PlannedSpawns) != 0 || !strings.HasPrefix(cl.SkipReason, QuotaBlockedPrefix) {
		t.Fatalf("claude = %d spawns, skip %q; want held", len(cl.PlannedSpawns), cl.SkipReason)
	}
	if cl.Window == nil || cl.Window.RemainingPct != 0 || cl.TimeToReset != 4*time.Hour {
		t.Fatalf("held window = %+v ttr %s, want 0%% resetting in 4h", cl.Window, cl.TimeToReset)
	}

	in.Now = now.Add(4 * time.Hour)
	in.Quotas[0].Windows[1].ResetAt = in.Now.Add(time.Hour)
	if res := Plan(in); len(res.Profiles[1].PlannedSpawns) != 1 {
		t.Fatalf("after the hold: claude skip %q, want a spawn", res.Profiles[1].SkipReason)
	}
}

func TestHoldsRoundTrip(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 6, 19, 31, 0, 0, time.UTC)
	h := Holds{"agy/claude": {Until: now.Add(time.Hour)}, "agy/gemini": {Until: now.Add(-time.Minute)}}
	if err := SetHolds(home, h); err != nil {
		t.Fatal(err)
	}
	got := ReadHolds(home, now)
	if _, ok := got["agy/claude"]; !ok || len(got) != 1 {
		t.Fatalf("ReadHolds = %v, want only the live agy/claude hold", got)
	}
}

func TestQuotaNotice(t *testing.T) {
	now := time.Date(2026, 12, 6, 20, 1, 0, 0, time.UTC)
	tests := []struct {
		line  string
		until time.Duration
		ok    bool
	}{
		{"⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 4h30m24s.", 4*time.Hour + 30*time.Minute + 24*time.Second, true},
		{"Quota reached.", time.Hour, true},
		{"Fixed the burn hold for the third-party quota reached notice.", 0, false},
		{"limited until 00:31", 0, false},
	}
	for _, tt := range tests {
		until, _, ok := QuotaNotice(tt.line, now)
		if ok != tt.ok || (ok && !until.Equal(now.Add(tt.until))) {
			t.Errorf("QuotaNotice(%q) = %v %v, want %v %v", tt.line, until.Sub(now), ok, tt.until, tt.ok)
		}
	}
}

func TestTakeLapsed(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 7, 0, 31, 0, 0, time.UTC)
	if err := SetHolds(home, Holds{"agy/claude": {Until: now.Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
	if err := SetHolds(home, Holds{"agy/gemini": {Until: now.Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	gone, err := TakeLapsed(home, now)
	if err != nil || len(gone) != 1 || gone[0] != "agy/claude" {
		t.Fatalf("TakeLapsed = %v, %v; want [agy/claude]", gone, err)
	}
	if gone, _ = TakeLapsed(home, now); len(gone) != 0 {
		t.Fatalf("second TakeLapsed = %v, want none", gone)
	}
	if h := ReadHolds(home, now); len(h) != 1 || h["agy/gemini"].Until.IsZero() {
		t.Fatalf("holds left = %v, want agy/gemini", h)
	}
}

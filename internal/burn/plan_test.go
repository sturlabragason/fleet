package burn

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/runs"
)

func TestPlanSizingAndGates(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

	cfg := prefs.DefaultBurn()
	cfg.Profiles = []string{"pi", "agy", "claude-team"}
	cfg.Window = 18 * time.Hour
	cfg.ReservePct = 15
	cfg.WrapUpBefore = 30 * time.Minute
	cfg.MaxPerTick = 2
	cfg.MaxConcurrent = 3

	// 4 runs for pi averaging 5,000,000 tokens each -> above min_samples (3).
	history := []runs.Record{
		{Profile: "pi", Spend: &runs.Spend{Tokens: 4_000_000}},
		{Profile: "pi", Spend: &runs.Spend{Tokens: 6_000_000}},
		{Profile: "pi", Spend: &runs.Spend{Tokens: 5_000_000}},
	}

	quotas := []Quota{
		{
			// pi: 48M remaining of 60M (80%), reset in 6h (in window).
			// reserve = 9M, avail = 39M, mean = 5M -> N = 7, capped at MaxPerTick = 2.
			Profile: "pi", Reader: "nanogpt", Available: true,
			Windows: []Window{{
				Kind: "weekly", RemainingPct: 80, LimitTokens: 60_000_000, RemainingTokens: 48_000_000,
				ResetAt: now.Add(6 * time.Hour),
			}},
		},
		{
			// agy: 95% remaining, reset in 5 days -> outside 18h window.
			Profile: "agy", Reader: "agy", Available: true,
			Windows: []Window{{
				Kind: "weekly", RemainingPct: 95, ResetAt: now.Add(5 * 24 * time.Hour),
			}},
		},
		{
			// claude-team: overage ON -> skipped by safety gate.
			Profile: "claude-team", Reader: "ai-usagebar", Available: true, OverageOn: true,
			Windows: []Window{{
				Kind: "weekly", RemainingPct: 70, ResetAt: now.Add(4 * time.Hour),
			}},
		},
	}

	tasks := []Task{
		{UUID: "11111111-aaaa-bbbb-cccc-000000000001", Description: "first task", Effort: "pro", Urgency: 10},
		{UUID: "22222222-aaaa-bbbb-cccc-000000000002", Description: "second task", Effort: "light", Urgency: 8},
		{UUID: "33333333-aaaa-bbbb-cccc-000000000003", Description: "already running", Urgency: 12},
	}

	active := []ActiveAgent{
		{Name: "burn-33333333", Profile: "agy", Working: true, Live: true},
	}

	res := Plan(PlanInput{
		Now:        now,
		Config:     cfg,
		MaxWorking: 8,
		Quotas:     quotas,
		Runs:       history,
		Tasks:      tasks,
		Active:     active,
		DefaultDir: "/tmp/repo",
	})

	if !res.DryRun {
		t.Fatal("expected DryRun true")
	}
	if len(res.Profiles) != 3 {
		t.Fatalf("got %d profiles, want 3", len(res.Profiles))
	}

	// pi
	pi := res.Profiles[0]
	if !pi.InWindow || pi.ComputedN != 7 || pi.CappedN != 2 || pi.Samples != 3 {
		t.Fatalf("pi plan mismatch: %+v", pi)
	}
	if len(pi.PlannedSpawns) != 2 {
		t.Fatalf("pi PlannedSpawns = %d, want 2", len(pi.PlannedSpawns))
	}
	if pi.PlannedSpawns[0].Agent != "burn-11111111" || pi.PlannedSpawns[0].Effort != "standard" {
		t.Fatalf("first spawn = %+v", pi.PlannedSpawns[0])
	}
	if pi.PlannedSpawns[1].Agent != "burn-22222222" || pi.PlannedSpawns[1].Effort != "light" {
		t.Fatalf("second spawn = %+v", pi.PlannedSpawns[1])
	}

	// agy outside window
	agy := res.Profiles[1]
	if agy.InWindow || !strings.Contains(agy.SkipReason, "outside burn window") || !strings.HasSuffix(agy.SkipReason, "burns from Thu 18:00") {
		t.Fatalf("agy plan = %+v", agy)
	}

	// claude-team overage gate
	ct := res.Profiles[2]
	if !strings.Contains(ct.SkipReason, "overage") {
		t.Fatalf("claude-team skip = %q, want overage reason", ct.SkipReason)
	}
}

func TestPlanWrapUpAndReserve(t *testing.T) {
	now := time.Date(2026, 11, 22, 23, 40, 0, 0, time.UTC)
	cfg := prefs.DefaultBurn()
	cfg.WrapUpBefore = 30 * time.Minute
	cfg.ReservePct = 15

	res := Plan(PlanInput{
		Now:    now,
		Config: cfg,
		Quotas: []Quota{
			{
				Profile: "pi", Reader: "nanogpt", Available: true,
				Windows: []Window{{Kind: "weekly", RemainingPct: 50, ResetAt: now.Add(20 * time.Minute)}},
			},
			{
				Profile: "agy", Reader: "agy", Available: true,
				Windows: []Window{{Kind: "weekly", RemainingPct: 12, ResetAt: now.Add(2 * time.Hour)}},
			},
		},
		Active: []ActiveAgent{
			{Name: "burn-aaaaaaaa", Profile: "pi", Working: true, Live: true},
			{Name: "regular-agent", Profile: "pi", Working: true},
		},
	})

	if len(res.Profiles[0].WrapUps) != 1 || res.Profiles[0].WrapUps[0].Agent != "burn-aaaaaaaa" {
		t.Fatalf("expected 1 wrap-up for burn-aaaaaaaa, got %+v", res.Profiles[0].WrapUps)
	}
	if !strings.Contains(res.Profiles[1].SkipReason, "reserve") {
		t.Fatalf("expected reserve skip, got %q", res.Profiles[1].SkipReason)
	}
}

func TestPlanProjectAllowlist(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	cfg := prefs.DefaultBurn()
	cfg.PerProfile["claude-scoped"] = prefs.BurnProfile{
		ReservePct: -1,
		Projects:   []string{"client-a"},
	}
	res := Plan(PlanInput{
		Now:    now,
		Config: cfg,
		Quotas: []Quota{{
			Profile: "claude-scoped", Reader: "ai-usagebar", Available: true,
			Windows: []Window{{Kind: "weekly", RemainingPct: 80, ResetAt: now.Add(2 * time.Hour)}},
		}},
		Tasks: []Task{
			{UUID: "aaaaaaaa-0000-0000-0000-000000000001", Description: "other project", Project: "internal", Urgency: 10},
			{UUID: "bbbbbbbb-0000-0000-0000-000000000002", Description: "allowed project", Project: "client-a", Urgency: 5},
		},
	})
	spawns := res.Profiles[0].PlannedSpawns
	if len(spawns) != 1 || spawns[0].Agent != "burn-bbbbbbbb" {
		t.Fatalf("expected only client-a task burn-bbbbbbbb, got %+v", spawns)
	}
}

func TestDropPendingReview(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"branch", "fleet/burn-aaaaaaaa"},
	} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	got := DropPendingReview(t.Context(), []Task{
		{UUID: "aaaaaaaa-0000-0000-0000-000000000001"},
		{UUID: "bbbbbbbb-0000-0000-0000-000000000002"},
	}, dir)
	if len(got) != 1 || got[0].AgentName() != "burn-bbbbbbbb" {
		t.Fatalf("want only burn-bbbbbbbb, got %+v", got)
	}
}

func TestPlanAgyGroup(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	// Group names as `agy -p /quota` prints them; Gemini resets first.
	windows := []Window{
		{Group: "Gemini Models", Kind: "weekly", RemainingPct: 91, ResetAt: now.Add(4 * time.Hour)},
		{Group: "Claude and GPT models", Kind: "weekly", RemainingPct: 40, ResetAt: now.Add(6 * time.Hour)},
	}
	tests := []struct {
		group     string
		wantGroup string
		wantSkip  string
	}{
		{group: "", wantGroup: "Gemini Models"},
		{group: "claude", wantGroup: "Claude and GPT models"},
		{group: "GEMINI", wantGroup: "Gemini Models"},
		{group: "argon", wantSkip: `no weekly quota window in group "argon"`},
	}
	for _, tc := range tests {
		t.Run(tc.group, func(t *testing.T) {
			cfg := prefs.DefaultBurn()
			cfg.PerProfile["agy"] = prefs.BurnProfile{ReservePct: -1, Groups: []string{tc.group}}
			res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{{Profile: "agy", Reader: "agy", Available: true, Windows: windows}}})
			pp := res.Profiles[0]
			if tc.wantSkip != "" {
				if pp.SkipReason != tc.wantSkip {
					t.Fatalf("skip = %q, want %q", pp.SkipReason, tc.wantSkip)
				}
				return
			}
			if pp.Window == nil || pp.Window.Group != tc.wantGroup {
				t.Fatalf("window = %+v, want group %q", pp.Window, tc.wantGroup)
			}
		})
	}
}

func TestPlanWeeklyOnly(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 31, 0, 0, time.UTC)
	fiveH := Window{Kind: "5h", RemainingPct: 83, ResetAt: now.Add(4 * time.Hour)}
	weekly := Window{Kind: "weekly", RemainingPct: 90, ResetAt: now.Add(100 * time.Hour)}
	tests := []struct {
		name     string
		kind     string
		windows  []Window
		wantKind string
		wantSkip string
	}{
		{name: "5h only never burns", windows: []Window{fiveH}, wantSkip: "no weekly quota window reported"},
		{name: "weekly picked over sooner 5h", windows: []Window{fiveH, weekly}, wantKind: "weekly"},
		{name: "explicit 5h opts in", kind: "5h", windows: []Window{fiveH, weekly}, wantKind: "5h"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := prefs.DefaultBurn()
			cfg.PerProfile["claude"] = prefs.BurnProfile{ReservePct: -1, QuotaWindow: tc.kind}
			res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{{Profile: "claude", Available: true, Windows: tc.windows}}})
			pp := res.Profiles[0]
			if tc.wantSkip != "" {
				if pp.SkipReason != tc.wantSkip || pp.Window != nil {
					t.Fatalf("skip = %q window = %+v, want %q", pp.SkipReason, pp.Window, tc.wantSkip)
				}
				return
			}
			if pp.Window == nil || pp.Window.Kind != tc.wantKind {
				t.Fatalf("window = %+v, want kind %q", pp.Window, tc.wantKind)
			}
		})
	}
}

func TestCollectReviewBranches(t *testing.T) {
	git := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)
		if out, err := exec.CommandContext(t.Context(), "git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	root := t.TempDir()
	a, b := filepath.Join(root, "repo-a"), filepath.Join(root, "repo-b")
	for _, d := range []string{a, b} {
		git(root, "init", "-q", "-b", "main", d)
		git(d, "commit", "-q", "--allow-empty", "-m", "init")
		git(d, "switch", "-q", "-c", "fleet/burn-"+filepath.Base(d)[5:]+"0000000")
		git(d, "commit", "-q", "--allow-empty", "-m", "feat: work")
		git(d, "switch", "-q", "main")
	}
	wt := filepath.Join(root, "repo-a.wt")
	git(a, "worktree", "add", "-q", wt, "-b", "fleet/other")

	got, err := CollectReviewBranches(t.Context(), []string{a, wt, b, filepath.Join(root, "missing")})
	if err == nil {
		t.Error("want an error for the missing dir")
	}
	want := []string{"repo-a:fleet/burn-a0000000", "repo-b:fleet/burn-b0000000"}
	var have []string
	for _, br := range got {
		have = append(have, br.Repo+":"+br.Branch)
	}
	if !slices.Equal(have, want) {
		t.Fatalf("branches = %v, want %v", have, want)
	}
}

func TestPlanAgyGroups(t *testing.T) {
	now := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	quota := Quota{Profile: "agy", Reader: "agy", Available: true, Windows: []Window{
		{Group: "Gemini Models", Kind: "weekly", RemainingPct: 91, ResetAt: now.Add(4 * time.Hour)},
		{Group: "Claude and GPT models", Kind: "weekly", RemainingPct: 60, ResetAt: now.Add(10 * time.Minute)},
	}}
	cfg := prefs.DefaultBurn()
	cfg.PerProfile["agy"] = prefs.BurnProfile{
		ReservePct:  -1,
		MaxPerTick:  1,
		Groups:      []string{"gemini", "claude"},
		GroupModels: map[string]string{"claude": "claude-opus-5-5-high"},
	}
	tasks := []Task{{UUID: "11111111-a", Description: "a"}, {UUID: "22222222-b", Description: "b"}}

	t.Run("each group on its own window", func(t *testing.T) {
		quota := quota
		quota.Windows = slices.Clone(quota.Windows)
		quota.Windows[1].ResetAt = now.Add(3 * time.Hour)
		res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{quota}, Tasks: tasks})
		if len(res.Profiles) != 2 {
			t.Fatalf("want 2 plans, got %d", len(res.Profiles))
		}
		for i, want := range []struct{ group, window, model string }{
			{"gemini", "Gemini Models", ""},
			{"claude", "Claude and GPT models", "claude-opus-5-5-high"},
		} {
			pp := res.Profiles[i]
			if pp.Group != want.group || pp.Window == nil || pp.Window.Group != want.window {
				t.Fatalf("plan %d = group %q window %+v, want %q on %q", i, pp.Group, pp.Window, want.group, want.window)
			}
			if len(pp.PlannedSpawns) != 1 || pp.PlannedSpawns[0].Model != want.model {
				t.Fatalf("plan %d spawns = %+v, want one with model %q", i, pp.PlannedSpawns, want.model)
			}
		}
		if res.Profiles[0].PlannedSpawns[0].Task.UUID == res.Profiles[1].PlannedSpawns[0].Task.UUID {
			t.Fatal("both groups took the same task")
		}
	})

	t.Run("a model the tool refuses plans no spawns", func(t *testing.T) {
		quota := quota
		quota.Windows = slices.Clone(quota.Windows)
		quota.Windows[1].ResetAt = now.Add(3 * time.Hour)
		refused := `model "claude-opus-5-5-high" is not one profile agy's tool offers`
		res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{quota}, Tasks: tasks,
			ModelErrors: map[string]string{ModelKey("agy", "claude-opus-5-5-high"): refused}})
		if len(res.Profiles[0].PlannedSpawns) != 1 {
			t.Fatalf("gemini group spawns = %+v, want 1", res.Profiles[0].PlannedSpawns)
		}
		pp := res.Profiles[1]
		if len(pp.PlannedSpawns) != 0 || pp.SkipReason != "model refused: "+refused {
			t.Fatalf("claude group = spawns %+v skip %q, want none and the refusal", pp.PlannedSpawns, pp.SkipReason)
		}
	})

	t.Run("wrap-up reaches only the group's agents", func(t *testing.T) {
		res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{quota}, Active: []ActiveAgent{
			{Name: "burn-9e000001", Profile: "agy", Working: true, Live: true, Model: "gemini-4-neon-high"},
			{Name: "burn-c1000001", Profile: "agy", Working: true, Live: true, Model: "claude-opus-5-5-high"},
		}})
		if w := res.Profiles[0].WrapUps; len(w) != 0 {
			t.Fatalf("gemini group wrapped up %+v; its reset is hours away", w)
		}
		if w := res.Profiles[1].WrapUps; len(w) != 1 || w[0].Agent != "burn-c1000001" {
			t.Fatalf("claude group wrap-ups = %+v, want burn-c1000001 only", w)
		}
	})
}

// agy prints the epoch as the reset of a group nobody has used yet: its
// windows start on first use. Burns run only before a known weekly reset, so
// an unused window is not burnable; a used one with no reset is a missing reading.
func TestPlanAgyWindowNotStarted(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 30, 0, 0, time.UTC)
	tests := []struct {
		name     string
		left     float64
		wantIn   bool
		wantSkip string
	}{
		{name: "unused", left: 100, wantSkip: "window not started"},
		{name: "used", left: 60, wantSkip: "reset time unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := prefs.DefaultBurn()
			cfg.PerProfile["agy"] = prefs.BurnProfile{Groups: []string{"claude"}}
			windows := []Window{{Group: "Claude and GPT models", Kind: "weekly", RemainingPct: tc.left}}
			res := Plan(PlanInput{Now: now, Config: cfg, Quotas: []Quota{{Profile: "agy", Reader: "agy", Available: true, Windows: windows}}})
			pp := res.Profiles[0]
			if pp.InWindow != tc.wantIn {
				t.Fatalf("in window = %v, want %v (skip %q)", pp.InWindow, tc.wantIn, pp.SkipReason)
			}
			if tc.wantSkip != "" && pp.SkipReason != tc.wantSkip {
				t.Fatalf("skip = %q, want %q", pp.SkipReason, tc.wantSkip)
			}
		})
	}
}

// Worker agents that only start with "burn-" (burn-fixed, burn-visible) must
// not fill the burn concurrency cap; only burn-<id8> agents do.
func TestPlanCapCountsOnlyBurnAgents(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, time.UTC)
	cfg := prefs.DefaultBurn()
	cfg.Profiles = []string{"pi"}
	cfg.Window = 18 * time.Hour
	cfg.ReservePct = 15
	cfg.MaxPerTick = 2
	cfg.MaxConcurrent = 3
	active := []ActiveAgent{
		{Name: "burn-3c2c1853", Profile: "agy", Live: true},
		{Name: "burn-fixed", Profile: "copilot", Live: true, Working: true},
		{Name: "burn-visible", Profile: "copilot", Live: true},
		{Name: "burn-weekly-only", Profile: "copilot", Live: true},
	}
	res := Plan(PlanInput{
		Now:    now,
		Config: cfg,
		Quotas: []Quota{{Profile: "pi", Reader: "nanogpt", Available: true, Windows: []Window{{
			Kind: "weekly", RemainingPct: 80, ResetAt: now.Add(6 * time.Hour),
		}}}},
		Tasks: []Task{
			{UUID: "11111111-aaaa-bbbb-cccc-000000000001", Description: "a"},
			{UUID: "22222222-aaaa-bbbb-cccc-000000000002", Description: "b"},
		},
		Active: active,
	})
	if got := len(res.Profiles[0].PlannedSpawns); got != 2 {
		t.Fatalf("planned %d spawns, want 2 (skip %q)", got, res.Profiles[0].SkipReason)
	}
}

func TestIsBurnAgent(t *testing.T) {
	for name, want := range map[string]bool{
		"burn-3c2c1853": true, "burn-fixed": false, "burn-weekly-only": false,
		"burn-3C2C1853": false, "burn-3c2c185": false, "x-3c2c1853": false,
	} {
		if got := IsBurnAgent(name); got != want {
			t.Errorf("IsBurnAgent(%q) = %v, want %v", name, got, want)
		}
	}
}

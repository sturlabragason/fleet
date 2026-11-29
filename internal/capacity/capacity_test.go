package capacity

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestOf(t *testing.T) {
	cfg := map[string]prefs.Account{"work": {Profiles: []string{"copilot-work"}}}
	tests := []struct {
		name string
		p    tools.Profile
		want string
	}{
		{"claude-personal", tools.Profile{Env: map[string]string{"CLAUDE_CONFIG_DIR": "$HOME/.claude-personal"}}, "claude-personal"},
		{"claude-personal-admiral", tools.Profile{Env: map[string]string{"CLAUDE_CONFIG_DIR": "$HOME/.claude-personal/"}}, "claude-personal"},
		{"codex-x", tools.Profile{Env: map[string]string{"CODEX_HOME": "/h/.codex-x", "TERM": "x"}}, "codex-x"},
		{"copilot-work", tools.Profile{}, "work"},
		{"copilot", tools.Profile{}, "copilot"},
	}
	for _, tc := range tests {
		if got := Of(tc.name, tc.p, cfg); got != tc.want {
			t.Errorf("Of(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseLimitText(t *testing.T) {
	cph, _ := time.LoadLocation("Europe/Copenhagen")
	at := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, cph) }
	tests := []struct {
		s    string
		now  time.Time
		want time.Time
		ok   bool
	}{
		{"You've hit your 5-hour limit · resets 11:30pm (Europe/Copenhagen)", at(27, 18, 49), at(27, 23, 30), true},
		{"Usage limit reached · continuing automatically at 11:30pm · esc to cancel", at(27, 18, 49), at(27, 23, 30), true},
		{"You've hit your limit · resets 23:30", at(28, 0, 10), at(27, 23, 30), true}, // read after midnight: past
		{"You've hit your weekly limit · resets 3am", at(27, 23, 0), at(28, 3, 0), true},
		{"You've hit your limit · resets 12am", at(27, 22, 0), at(28, 0, 0), true},
		{"the rate limit resets every hour", at(27, 12, 0), time.Time{}, false},
		{"hit your limit · resets 13pm", at(27, 12, 0), time.Time{}, false},
	}
	for _, tc := range tests {
		got, ok := ParseLimitText(tc.s, tc.now)
		if ok != tc.ok || !got.Equal(tc.want) {
			t.Errorf("ParseLimitText(%q) = %v %v, want %v %v", tc.s, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHeld(t *testing.T) {
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.UTC)
	profiles := map[string]tools.Profile{
		"cp":  {Env: map[string]string{"CLAUDE_CONFIG_DIR": "/h/.claude-personal"}},
		"csb": {Env: map[string]string{"CLAUDE_CONFIG_DIR": "/h/.claude-sb"}},
		"cop": {},
	}
	cfg := map[string]prefs.Account{
		"claude-personal": {MaxAgents: 2},
		"claude-sb":       {Reserve: 25, UsageBar: "anthropic@sb"},
	}
	ag := func(p, st string) *board.Agent { return &board.Agent{Profile: p, Status: st} }
	tests := []struct {
		name   string
		agents map[string]*board.Agent
		st     State
		prof   string
		want   string // "" = admitted
	}{
		{"under max", map[string]*board.Agent{"a": ag("cp", "working"), "q": ag("cp", "queued")}, State{}, "cp", ""},
		{"at max", map[string]*board.Agent{"a": ag("cp", "working"), "b": ag("cp", "idle"), "p": ag("cp", "parked")}, State{}, "cp", "account claude-personal: 2/2 agents (max_agents)"},
		{"limited from board", map[string]*board.Agent{"a": {Profile: "cop", Status: "limited", LimitUntil: now.Add(time.Hour)}}, State{}, "cop", "account cop: limited until 21:00"},
		{"limited from state", nil, State{Limited: map[string]Episode{"claude-sb": {Until: now.Add(2 * time.Hour)}}}, "csb", "account claude-sb: limited until 22:00"},
		{"limit over", nil, State{Limited: map[string]Episode{"claude-sb": {Until: now.Add(-time.Minute)}}}, "csb", ""},
		{"in reserve", nil, State{Usage: map[string]Reading{"claude-sb": {Used: 80, At: now}}}, "csb", "account claude-sb: 80% of 5h used, reserve 25%"},
		{"under reserve", nil, State{Usage: map[string]Reading{"claude-sb": {Used: 70, At: now}}}, "csb", ""},
		{"stale reading", nil, State{Usage: map[string]Reading{"claude-sb": {Used: 99, At: now.Add(-time.Hour)}}}, "csb", ""},
		{"other account free", map[string]*board.Agent{"a": ag("cp", "working"), "b": ag("cp", "idle")}, State{}, "csb", ""},
	}
	for _, tc := range tests {
		g := New(now, cfg, profiles, tc.st)
		g.Count(tc.agents)
		got, held := g.Held(tc.prof)
		if held != (tc.want != "") || got != tc.want {
			t.Errorf("%s: Held = %q %v, want %q", tc.name, got, held, tc.want)
		}
	}
}

func TestLinesAndState(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 27, 20, 0, 0, 0, time.UTC)
	if err := Update(home, func(s *State) bool {
		s.Limited = map[string]Episode{"claude-sb": {Until: now.Add(time.Hour)}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	g := New(now, map[string]prefs.Account{"claude-personal": {MaxAgents: 2}}, nil, Load(home))
	g.Count(map[string]*board.Agent{"a": {Profile: "claude-personal", Status: "idle"}})
	got := strings.Join(g.Lines(), "\n")
	want := "account claude-personal: 1/2 agents\naccount claude-sb: 0 agents, limited until 21:00"
	if got != want {
		t.Fatalf("Lines:\n%s\nwant:\n%s", got, want)
	}
}

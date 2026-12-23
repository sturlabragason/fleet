package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
)

func richAgent(now time.Time) *board.Agent {
	return &board.Agent{Name: "tile-design", Profile: "claude-copilot", Status: "idle",
		StatusSince: now.Add(-4 * time.Minute), Created: now.Add(-30 * time.Minute),
		Model: "claude-opus-5.5", Effort: "pro", LeadBy: "squad-lead",
		LastLine: "waiting on 1 background job",
		Card:     &board.Card{Goal: "Overview tiles carry more useful info per agent: design review, then implement it end to end with tests"},
		Report: &board.Report{State: "question", At: now.Add(-3 * time.Minute),
			Summary: "Design page live; should medium tiles drop the profile to make room for the goal on a second row?\nnext: build option A\nrisks: none"}}
}

// TestRichTileFields: a medium and a large card each show every field in
// its fixed row, cut to the card, and keep the card's height.
func TestRichTileFields(t *testing.T) {
	zone.NewGlobal()
	for _, tc := range []struct {
		name    string
		tw, th  int
		want    []string
		wantNot []string
	}{
		{"medium", 50, 9, []string{"◇ Overview tiles", "› waiting on 1 background job", "? question 3m: Design page", "→ build option A"},
			[]string{"opus-5.5", "risks"}},
		{"large", 72, 12, []string{"◇ Overview tiles", "› waiting", "? question 3m: Design page", "→ build option A", "opus-5.5 · pro · task 30m · ↑ squad-lead"},
			[]string{"risks"}},
	} {
		m, _ := overview(200, 40, 1)
		a := richAgent(m.now())
		m.setAgents([]*board.Agent{a})
		v := ansi.Strip(m.tileSized(a, tc.tw, tc.th))
		lines := strings.Split(v, "\n")
		if len(lines) != tc.th {
			t.Errorf("%s: %d lines, want %d\n%s", tc.name, len(lines), tc.th, v)
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w != tc.tw {
				t.Errorf("%s: line %q is %d wide, want %d", tc.name, l, w, tc.tw)
			}
		}
		for _, s := range tc.want {
			if !strings.Contains(v, s) {
				t.Errorf("%s: no %q in\n%s", tc.name, s, v)
			}
		}
		for _, s := range tc.wantNot {
			if strings.Contains(v, s) {
				t.Errorf("%s: %q should not show in\n%s", tc.name, s, v)
			}
		}
		if p := os.Getenv("FLEET_TILE_CAPTURE"); p != "" {
			f, _ := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			_, _ = f.WriteString(v + "\n")
			_ = f.Close()
		}
	}
}

func TestWrapN(t *testing.T) {
	for _, tc := range []struct {
		s, pre string
		w, n   int
		want   []string
	}{
		{"short", "◇ ", 20, 2, []string{"◇ short"}},
		{"one two three four five six", "", 10, 2, []string{"one two", "three fou…"}},
		{"one two three", "", 10, 2, []string{"one two", "three"}},
		{"", "◇ ", 10, 2, nil},
	} {
		got := wrapN(tc.s, tc.pre, tc.w, tc.n)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("wrapN(%q, %d, %d) = %q, want %q", tc.s, tc.w, tc.n, got, tc.want)
		}
		for _, r := range got {
			if ansi.StringWidth(r) > tc.w {
				t.Errorf("wrapN row %q wider than %d", r, tc.w)
			}
		}
	}
}

// TestRichTileFallsBackEmpty: an agent with no card, report or line still
// gets a full-height card, with "no report yet" in the report row.
func TestRichTileFallsBackEmpty(t *testing.T) {
	zone.NewGlobal()
	m, _ := overview(200, 40, 1)
	a := &board.Agent{Name: "bare", Profile: "copilot", Status: "queued"}
	v := ansi.Strip(m.tileSized(a, 40, 9))
	if strings.Count(v, "\n") != 8 || !strings.Contains(v, "no report yet") || strings.Contains(v, nowMark) {
		t.Fatalf("bare medium card:\n%s", v)
	}
}

func TestGoalOf(t *testing.T) {
	for _, tc := range []struct {
		a    board.Agent
		want string
	}{
		{board.Agent{Goal: "x", Card: &board.Card{Goal: "card goal"}}, "card goal"},
		{board.Agent{Goal: "\nfirst line\nsecond"}, "first line"},
		{board.Agent{Goal: "Rules:\n- Fix it.\n- Ship it.\n\nFeature: a live bar\nmore"}, "Feature: a live bar"},
		{board.Agent{Goal: "Rules:\n- Fix it.\n\n## Your task\n\nSturla: rework the tiles"}, "Sturla: rework the tiles"},
		{board.Agent{Goal: "Rules:\n- Fix it."}, ""},
	} {
		if got := goalOf(&tc.a); got != tc.want {
			t.Errorf("goalOf(%q) = %q, want %q", tc.a.Goal, got, tc.want)
		}
	}
}

// TestRichTileBarRowFits: a long roll-up bar on the narrowest medium card
// drops the subagent dots instead of wrapping the card a row taller.
func TestRichTileBarRowFits(t *testing.T) {
	zone.NewGlobal()
	m, _ := overview(200, 40, 1)
	a := richAgent(m.now())
	a.Subagents = []status.Subagent{{State: status.SubRunning}, {State: status.SubRunning}}
	m.setAgents([]*board.Agent{a})
	m.bars = map[string]board.Bar{a.Name: {Known: true, Squad: true, Pct: 40, State: "question"}}
	v := ansi.Strip(m.tileSized(a, 34, 9))
	if strings.Count(v, "\n") != 8 || !strings.Contains(v, "Σ40% question") {
		t.Fatalf("narrow medium card:\n%s", v)
	}
}

// TestReportHeadAnswered: a blocked report the agent has moved past is
// dimmed and relabelled; one still waiting on an answer stays red.
func TestReportHeadAnswered(t *testing.T) {
	now := time.Now()
	rep := &board.Report{State: "blocked", At: now.Add(-6 * time.Minute), Summary: "release failed"}
	_, red := reportStyle("blocked")
	for _, tc := range []struct {
		name         string
		a            *board.Agent
		glyph, label string
		dim          bool
	}{
		{"answered and working", &board.Agent{Status: "working", TurnAt: now.Add(-time.Minute), Report: rep}, answeredMark, "answered (was blocked)", true},
		{"still waiting", &board.Agent{Status: "idle", TurnAt: now.Add(-time.Hour), Report: rep}, "✗", "blocked", false},
	} {
		g, l, c := reportHead(tc.a)
		if g != tc.glyph || l != tc.label {
			t.Errorf("%s: got %q %q, want %q %q", tc.name, g, l, tc.glyph, tc.label)
		}
		if want := map[bool]any{true: colIdle, false: red}[tc.dim]; c != want {
			t.Errorf("%s: colour %v, want %v", tc.name, c, want)
		}
	}
}

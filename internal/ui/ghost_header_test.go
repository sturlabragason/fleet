package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/capacity"
)

var ghostNow = time.Date(2026, 12, 15, 22, 0, 0, 0, time.Local)

// headerModel is a 120×30 overview at ghostNow with the given agents.
func headerModel(t *testing.T, s Style, as ...*board.Agent) *Model {
	t.Helper()
	zone.NewGlobal()
	m := New(&fakeBE{}, "")
	m.now = func() time.Time { return ghostNow }
	m.SetStyle(s)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.setAgents(as)
	return m
}

func meters(used ...float64) map[string]capacity.Meter {
	ms := map[string]capacity.Meter{}
	for i, u := range used {
		name := string(rune('a' + i))
		ms[name] = capacity.Meter{Windows: []capacity.Window{{Kind: "5h", Used: u, Reset: ghostNow.Add(72 * time.Minute)}}}
	}
	return ms
}

func TestCondition(t *testing.T) {
	ag := func(status string, since time.Duration) *board.Agent {
		return &board.Agent{Name: "x", Status: status, StatusSince: ghostNow.Add(-since)}
	}
	for _, c := range []struct {
		name   string
		agents []*board.Agent
		used   []float64
		want   int
	}{
		{"all calm", []*board.Agent{ag("working", time.Hour), ag("idle", time.Hour)}, []float64{40}, condGreen},
		{"an error", []*board.Agent{ag("error", time.Minute)}, nil, condRed},
		{"stuck counts as error", []*board.Agent{ag("stuck", time.Minute)}, nil, condRed},
		{"quota at 95", nil, []float64{95}, condRed},
		{"quota at 80", nil, []float64{80}, condAmber},
		{"waiting over 5 min", []*board.Agent{ag("waiting", 6*time.Minute)}, nil, condAmber},
		{"waiting under 5 min", []*board.Agent{ag("waiting", 2*time.Minute)}, nil, condGreen},
		{"error beats amber", []*board.Agent{ag("waiting", time.Hour), ag("error", 0)}, []float64{85}, condRed},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := condition(c.agents, quotas(meters(c.used...), ghostNow), ghostNow); got != c.want {
				t.Fatalf("condition %s, want %s", condWord[got], condWord[c.want])
			}
		})
	}
}

// TestGhostHeader is the ghost header's end state, golden.
func TestGhostHeader(t *testing.T) {
	m := headerModel(t, Style{Ghost: true, Cards: true},
		&board.Agent{Name: "w", Status: "waiting", StatusSince: ghostNow.Add(-6 * time.Minute)})
	m.ghost.start = ghostNow.Add(-65 * time.Minute)
	ms := meters(82, 30)
	ms["a"] = capacity.Meter{Windows: append(ms["a"].Windows, capacity.Window{Kind: "weekly", Used: 40})}
	ms["old"] = capacity.Meter{Windows: []capacity.Window{{Kind: "5h", Used: 99, Reset: ghostNow.Add(-time.Minute)}}}
	m.ghost.gauges = &Gauges{Busy: 2, Limit: 4, Meters: ms}
	m.juice.day, m.juice.landed = ghostNow.Format(time.DateOnly), map[string]bool{"x": true, "y": true}
	got := ansi.Strip(m.header())
	t.Log("\n" + got)
	want := "  AMBER   T+01:05  SLOTS 2/4  a 5h ████░ 82% ↻1h12m  b 5h ██░░░ 30% ↻1h12m  ◆ 2 LANDED"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("ghost header\n got %q\nwant %q…", got, want)
	}
}

// TestClassicUnchanged proves ghost state never reaches the classic frame,
// and a live switch to ghost and back draws classic byte for byte.
func TestClassicUnchanged(t *testing.T) {
	as := []*board.Agent{{Name: "a", Status: "error"}, {Name: "b", Status: "working"}}
	m := headerModel(t, Style{}, as...)
	before := m.View().Content
	m.ghost.start = ghostNow.Add(-time.Hour)
	m.ghost.gauges = &Gauges{Busy: 1, Meters: meters(97)}
	m.ghost.cards = cardState{cur: &titleCard{kind: cardLanded, n: 1, info: "x"}, frame: 3,
		notice: &titleCard{kind: cardQuota, info: "q"}, queue: []titleCard{{kind: cardBlocked, n: 1}}}
	if got := m.View().Content; got != before {
		t.Fatalf("ghost state changed the classic frame:\n%s\n---\n%s", ansi.Strip(before), ansi.Strip(got))
	}
	m.SetStyle(Style{Ghost: true, Cards: true})
	if ghost := m.View().Content; ghost == before {
		t.Fatal("ghost drew the classic frame")
	}
	m.SetStyle(Style{})
	if got := m.View().Content; got != before {
		t.Fatal("switching back to classic did not restore the classic frame")
	}
	if m.queueCard(cardLanded, "x", ""); len(m.ghost.cards.queue) != 1 {
		t.Fatal("classic queued a card")
	}
}

func TestQuotaCrossingCards(t *testing.T) {
	m := headerModel(t, Style{Ghost: true, Cards: true})
	if m.applyGauges(&Gauges{Meters: meters(96)}); m.ghost.cards.cur != nil {
		t.Fatal("the first read carded a quota already past 95 %")
	}
	m.applyGauges(&Gauges{Meters: meters(90)})
	if m.applyGauges(&Gauges{Meters: meters(96)}); m.ghost.cards.cur == nil || m.ghost.cards.cur.kind != cardQuota {
		t.Fatalf("crossing 95 %% showed no QUOTA card: %+v", m.ghost.cards)
	}
	if info := m.ghost.cards.cur.info; info != "a 5h 96% · resets in 1h12m" {
		t.Fatalf("QUOTA info %q", info)
	}
	two := headerModel(t, Style{Ghost: true, Cards: true})
	two.applyGauges(&Gauges{Meters: meters(90, 90)})
	two.applyGauges(&Gauges{Meters: meters(96, 97)})
	if c := two.ghost.cards; c.cur == nil || len(c.queue) != 1 || c.queue[0].n != 1 {
		t.Fatalf("two crossings: one card on screen, one queued: %+v", c)
	}
}

func TestGaugePollOnlyInGhost(t *testing.T) {
	m := headerModel(t, Style{})
	if m.gaugePoll()(&gaugeBE{}) != nil {
		t.Fatal("classic read the gauges")
	}
	m.SetStyle(Style{Ghost: true})
	if m.gaugePoll()(&gaugeBE{}) == nil {
		t.Fatal("ghost did not read the gauges")
	}
	if m.gaugePoll()(&gaugeBE{}) != nil {
		t.Fatal("gauges read again inside gaugeEvery")
	}
}

type gaugeBE struct{ fakeBE }

func (gaugeBE) Gauges() Gauges { return Gauges{Busy: 1} }

package ui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
)

// ghostModel is a model at a fixed minute with one rich agent whose screen
// changed in some of the last minutes, polled once a minute.
func ghostModel(t *testing.T) (*Model, *board.Agent) {
	t.Helper()
	zone.NewGlobal()
	m, _ := overview(200, 40, 1)
	start := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
	now := start
	m.now = func() time.Time { return now }
	a := richAgent(start)
	a.Status, a.StatusSince = "working", start
	busy := map[int]int{3: 1, 4: 3, 5: 2, 9: 1}
	for mn := range 12 {
		for i := range max(busy[mn], 1) {
			now = start.Add(time.Duration(mn)*time.Minute + time.Duration(i)*time.Second)
			if busy[mn] > 0 {
				a.LastChange = now
			}
			m.setAgents([]*board.Agent{a})
			m.observe([]*board.Agent{a})
		}
	}
	m.ctxPct = map[string]int{a.Name: 62}
	return m, a
}

// TestGhostTileClassicUnchanged: the ghost state (plates, traces, context)
// changes nothing on a classic tile, and a switch to ghost and back draws
// the same bytes as before.
func TestGhostTileClassicUnchanged(t *testing.T) {
	for _, sz := range [][2]int{{26, 6}, {34, 6}, {50, 9}, {72, 12}} {
		m, a := ghostModel(t)
		saved := m.plates
		m.plates, m.traces, m.ctxPct = nil, nil, nil
		bare := m.tileSized(a, sz[0], sz[1])
		m.plates = saved
		m.observe([]*board.Agent{a})
		m.ctxPct = map[string]int{a.Name: 91}
		if got := m.tileSized(a, sz[0], sz[1]); got != bare {
			t.Errorf("%v: ghost state moved a classic tile:\n%s\nwant\n%s", sz, got, bare)
		}
		m.SetStyle(Style{Ghost: true})
		_ = m.tileSized(a, sz[0], sz[1])
		m.SetStyle(Style{})
		if got := m.tileSized(a, sz[0], sz[1]); got != bare {
			t.Errorf("%v: classic differs after a ghost round trip", sz)
		}
	}
}

// TestGhostTileGolden: the end state of ghost tiles in each size.
func TestGhostTileGolden(t *testing.T) {
	for _, tc := range []struct {
		tw, th int
		want   string
	}{
		{34, 6, `┏━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃ 01 ○ tile-design               ┃
┃ WORKING 11m · opus-5.5         ┃
┃ CTX ▰▰▰▱▱  62% ⣀⣀⣀⣤⣿⣶⣀⣀⣀⣤⣀⣀    ┃
┃ › waiting on 1 background j…   ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛`},
		{50, 9, `┏━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃ 01 ○ tile-design                               ┃
┃ WORKING 11m · opus-5.5 · ↑ squad-lead          ┃
┃ CTX ▰▰▰▱▱  62% ⣀⣀⣀⣤⣿⣶⣀⣀⣀⣤⣀⣀                    ┃
┃ ◇ Overview tiles carry more useful info per…   ┃
┃ › waiting on 1 background job                  ┃
┃ ? question 14m: Design page live; should…      ┃
┃                                                ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛`},
		{26, 6, `┏━━━━━━━━━━━━━━━━━━━━━━━━┓
┃ 01 ○ tile-design       ┃
┃ WORKING 11m            ┃
┃ ▰▰▰▱▱  62% ⣤⣿⣶⣀⣀⣀⣤⣀⣀   ┃
┃ › waiting on 1 back…   ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━┛`},
	} {
		m, a := ghostModel(t)
		m.SetStyle(Style{Ghost: true})
		got := ansi.Strip(m.tileSized(a, tc.tw, tc.th))
		if got != tc.want {
			t.Errorf("%dx%d ghost tile:\n%s\nwant\n%s", tc.tw, tc.th, got, tc.want)
		}
	}
}

// TestGhostMetaWord: the state's first word goes to capitals whatever it
// is, so a word that stands in for the status (the phantom state's
// "unverified") reads right too.
func TestGhostMetaWord(t *testing.T) {
	m, a := ghostModel(t)
	a.Model, a.LeadBy = "", ""
	for state, want := range map[string]string{
		"working · question 3m": "WORKING · question 3m",
		"unverified 2m":         "UNVERIFIED 2m",
		"idle":                  "IDLE",
	} {
		if got := ansi.Strip(m.ghostMeta(a, state, 40, colIdle)); got != want {
			t.Errorf("%q: %q, want %q", state, got, want)
		}
	}
}

// TestGhostGaugeAmber: the CTX gauge turns amber at 80 % and shows -- for
// an unknown fill.
func TestGhostGaugeAmber(t *testing.T) {
	m, a := ghostModel(t)
	for _, tc := range []struct {
		pct  int
		ok   bool
		want string
	}{
		{79, true, lipgloss.NewStyle().Foreground(colWorking).Render("▰▰▰▰▱  79%")},
		{80, true, lipgloss.NewStyle().Foreground(colWaitA).Render("▰▰▰▰▱  80%")},
		{0, false, lipgloss.NewStyle().Foreground(colIdle).Render("▱▱▱▱▱   --")},
	} {
		m.ctxPct = map[string]int{}
		if tc.ok {
			m.ctxPct[a.Name] = tc.pct
		}
		if got := m.ghostGauge(a, 40, colWorking); !strings.Contains(got, tc.want) {
			t.Errorf("%d%%: gauge %q lacks %q", tc.pct, got, tc.want)
		}
	}
}

// TestTraceSpark: minutes before the trace began are blank, a minute with
// no change is the flat ⣀, the rest scale to the busiest minute, and a gap
// of more than traceMins clears the trace.
func TestTraceSpark(t *testing.T) {
	at := func(mn int) time.Time { return time.Unix(int64(mn)*60, 0) }
	for _, tc := range []struct {
		name  string
		polls [][2]int // minute, changes in it
		now   int
		w     int
		want  string
	}{
		{"new", nil, 100, 4, "   ⣀"},
		{"stall", [][2]int{{101, 0}, {102, 0}, {103, 0}}, 103, 4, "⣀⣀⣀⣀"},
		{"levels", [][2]int{{101, 1}, {102, 3}, {103, 2}}, 103, 4, "⣀⣤⣿⣶"},
		{"after last poll", [][2]int{{101, 3}}, 103, 4, "⣀⣿⣀⣀"},
		{"gap", [][2]int{{101, 3}, {130, 1}}, 130, 3, "⣀⣀⣿"},
	} {
		tr := &trace{start: 100, cur: 100, last: at(0)}
		ch := 0
		for _, p := range tc.polls {
			for range max(p[1], 1) {
				if p[1] > 0 {
					ch++
				}
				tr.see(int64(p[0]), at(ch))
			}
		}
		if got := tr.spark(at(tc.now), tc.w); got != tc.want {
			t.Errorf("%s: spark %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestPlates: numbers go in order of creation, stay with an agent while it
// lives, and a closed agent's number goes to the next new one.
func TestPlates(t *testing.T) {
	m, _ := overview(200, 40, 1)
	t0 := time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC)
	ag := func(n string, mins int) *board.Agent {
		return &board.Agent{Name: n, Created: t0.Add(time.Duration(mins) * time.Minute)}
	}
	b, c, d := ag("b", 1), ag("c", 2), ag("d", 3)
	m.observe([]*board.Agent{c, b})
	m.observe([]*board.Agent{c, d})
	if m.plates["b"] != 0 || m.plates["c"] != 2 || m.plates["d"] != 1 {
		t.Errorf("plates %v, want c 2, d 1 (b's freed number)", m.plates)
	}
}

type ctxBE struct {
	*fakeBE
	asked int
}

func (c *ctxBE) Context() map[string]int { c.asked++; return map[string]int{"a": 50} }

// TestPollContextGhostOnly: a classic overview never reads context fill,
// so its poll does no new work (ADR-342 motion and CPU budget).
func TestPollContextGhostOnly(t *testing.T) {
	be := &ctxBE{fakeBE: &fakeBE{}}
	m := New(be, "")
	if msg := m.poll()().(agentsMsg); be.asked != 0 || msg.ctxPct != nil {
		t.Fatalf("classic poll asked for context %d times", be.asked)
	}
	m.SetStyle(Style{Ghost: true})
	if msg := m.poll()().(agentsMsg); be.asked != 1 || msg.ctxPct["a"] != 50 {
		t.Fatalf("ghost poll: asked %d, ctx %v", be.asked, msg.ctxPct)
	}
}

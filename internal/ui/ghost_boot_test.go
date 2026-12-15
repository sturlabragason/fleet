package ui

import (
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
)

type ghostBE struct {
	fakeBE
	huds []string
}

func (g *ghostBE) BootChecks() []BootCheck {
	return []BootCheck{
		{Name: "tmux", Value: "socket fleet", Level: BootOK},
		{Name: "code map", Value: "stale", Level: BootStale},
		{Name: "reports", Value: "2 unread", Level: BootInfo},
	}
}

func (g *ghostBE) SetHUD(n string) error { g.huds = append(g.huds, n); return nil }

var ghostOn = Style{Ghost: true, Motion: true, Boot: true}

func motionModel(t *testing.T, s Style, still bool) (*Model, *ghostBE) {
	t.Helper()
	t.Setenv(BootShownEnv, "")
	zone.NewGlobal()
	be := &ghostBE{}
	m := New(be, "")
	clk := time.Unix(1e9, 0)
	m.now = func() time.Time { return clk }
	m.SetStyle(s)
	m.SetStill(still)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.setAgents([]*board.Agent{{Name: "alpha", Status: "working"}, {Name: "bravo", Status: "waiting"}})
	m.sel = "alpha"
	return m, be
}

func noCJK(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			t.Fatalf("CJK rune %q in %q", r, s)
		}
	}
}

func TestBootStillShowsAllLinesAtOnce(t *testing.T) {
	m, _ := motionModel(t, ghostOn, true)
	c := m.bootStart()
	if m.boot == nil {
		t.Fatal("no boot in ghost with boot on")
	}
	m.Update(c()) // the checks only: a still boot rides no tick
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"FLEET // JACK-IN", "tmux", "socket fleet", "STALE", "2 unread", "CONDITION AMBER", "1 needs you"} {
		if !strings.Contains(v, want) {
			t.Errorf("boot end frame lacks %q:\n%s", want, v)
		}
	}
	noCJK(t, v)
	m.Update(animMsg{})
	if m.boot != nil {
		t.Error("a still boot outlives the housekeeping tick after its checks")
	}
	if m.bootStart() != nil {
		t.Error("the boot plays twice in one process")
	}
}

func TestBootKeySkipsAndTickStops(t *testing.T) {
	m, be := motionModel(t, ghostOn, false)
	m.bootStart()
	press(m, "enter")
	if m.boot != nil || len(be.shown) != 0 {
		t.Fatalf("key during boot: boot %v shown %v", m.boot, be.shown)
	}
	t.Setenv(BootShownEnv, "")
	m.bootStart()
	for i := range bootFrames {
		if m.boot == nil {
			t.Fatalf("boot ended after %d backdrop ticks", i)
		}
		m.Update(bgMsg{m.bg.gen})
	}
	if m.boot != nil {
		t.Error("the boot outlives bootFrames backdrop ticks")
	}
}

func TestBootOffInClassicAndWithoutBoot(t *testing.T) {
	for _, s := range []Style{{}, {Ghost: true, Motion: true}, {Boot: true}} {
		m, _ := motionModel(t, s, false)
		if m.bootStart() != nil || m.boot != nil {
			t.Errorf("style %+v starts a boot", s)
		}
	}
}

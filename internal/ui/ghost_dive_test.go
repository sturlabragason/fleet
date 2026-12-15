package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
)

func TestDiveRunsFourFramesThenShows(t *testing.T) {
	m, be := motionModel(t, ghostOn, false)
	if press(m, "enter"); m.dive == nil {
		t.Fatal("Enter in ghost with motion starts no dive")
	}
	if len(be.shown) != 0 {
		t.Fatal("shown before the dive ended")
	}
	tick := func(d time.Duration) tea.Cmd {
		now := m.now().Add(d)
		m.now = func() time.Time { return now }
		_, c := m.Update(bgMsg{m.bg.gen})
		return c
	}
	tick(diveDur / diveFrames)
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "┏") || !strings.Contains(v, "┛") {
		t.Errorf("dive frame has no frame:\n%s", v)
	}
	noCJK(t, v)
	if m.dive == nil {
		t.Fatal("dive ended early")
	}
	c := tick(diveDur)
	if m.dive != nil {
		t.Fatalf("dive outlives %v", diveDur)
	}
	runBatch(m, c)
	if len(be.shown) != 1 || be.shown[0] != "alpha" {
		t.Errorf("shown %v", be.shown)
	}
	if len(be.huds) != 1 || be.huds[0] != "alpha" {
		t.Errorf("huds %v", be.huds)
	}
}

func TestDiveSkippedWhenStillOrClassic(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     Style
		still bool
		hud   bool
	}{
		{"classic", Style{}, false, false},
		{"still", ghostOn, true, true},
		{"motion off", Style{Ghost: true}, false, true},
	} {
		m, be := motionModel(t, tc.s, tc.still)
		runCmd(m, press(m, "enter"))
		if m.dive != nil || len(be.shown) != 1 {
			t.Errorf("%s: dive %v shown %v", tc.name, m.dive, be.shown)
		}
		if got := len(be.huds) == 1; got != tc.hud {
			t.Errorf("%s: huds %v", tc.name, be.huds)
		}
	}
}

func TestKeyMidDiveEndsIt(t *testing.T) {
	m, be := motionModel(t, ghostOn, false)
	press(m, "enter")
	runCmd(m, press(m, "down"))
	if m.dive != nil || len(be.shown) != 1 {
		t.Errorf("key mid-dive: dive %v shown %v", m.dive, be.shown)
	}
}

func TestSurfaceThenUntarget(t *testing.T) {
	m, be := motionModel(t, ghostOn, false)
	be.target = "alpha"
	m.target = "alpha"
	press(m, "esc")
	if m.dive == nil || !m.dive.surface {
		t.Fatal("Esc in ghost starts no surface")
	}
	now := m.now().Add(surfaceDur)
	m.now = func() time.Time { return now }
	_, c := m.Update(bgMsg{m.bg.gen})
	runBatch(m, c)
	if m.dive != nil || be.untargets != 1 {
		t.Errorf("surface: dive %v untargets %d", m.dive, be.untargets)
	}
}

func TestClickMidDiveEndsItFirst(t *testing.T) {
	m, be := motionModel(t, ghostOn, false)
	press(m, "enter")
	runCmd(m, m.mouse(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 1}))
	if m.dive != nil || len(be.shown) == 0 || be.shown[0] != "alpha" {
		t.Errorf("click mid-dive: dive %v shown %v", m.dive, be.shown)
	}
}

// runBatch runs c like runCmd, opening batches; the backdrop's own ticks
// and patches are dropped.
func runBatch(m *Model, c tea.Cmd) {
	if c == nil {
		return
	}
	switch msg := c().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runBatch(m, c)
		}
	case nil, bgMsg, tea.RawMsg:
	default:
		_, c = m.Update(msg)
		runCmd(m, c)
	}
}

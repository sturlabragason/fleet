package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
)

func TestLandingJuice(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	land := func(agent, kind, detail string, at time.Time) board.Event {
		return board.Event{Time: at, Agent: agent, Kind: kind, Detail: detail}
	}
	for _, c := range []struct {
		name      string
		still     bool
		batches   []eventBatch
		landed    int
		flash     string // agent expected to flash, "" = none
		wantSound int
	}{
		{"backlog counts but never flashes", false, []eventBatch{{first: true, landed: []board.Event{
			land("a", board.KindMerge, "", now.Add(-time.Hour)),
			land("b", board.KindDoneCheck, "pass (exit 0)", now.Add(-time.Hour)),
			land("old", board.KindMerge, "", now.Add(-24*time.Hour)),
		}}}, 2, "", 0},
		{"a new landing flashes and sounds", false, []eventBatch{{first: true}, {landed: []board.Event{
			land("a", board.KindDoneCheck, "pass (exit 0)", now),
			land("a", board.KindMerge, "", now),
		}}}, 1, "a", 1},
		{"a failed check is no landing", false, []eventBatch{{first: true}, {landed: []board.Event{
			land("a", board.KindDoneCheck, "fail (exit 1, want 0)", now),
		}}}, 0, "", 0},
		{"still counts without a flash", true, []eventBatch{{first: true}, {landed: []board.Event{
			land("a", board.KindMerge, "", now),
		}}}, 1, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := New(&fakeBE{}, t.TempDir())
			m.now = func() time.Time { return now }
			m.SetStill(c.still)
			sounds := 0
			m.SetLandingSound(func() { sounds++ })
			for _, b := range c.batches {
				var kept []board.Event
				for _, e := range b.landed {
					if landing(e) {
						kept = append(kept, e)
					}
				}
				b.landed = kept
				if cmd := m.applyEvents(b); cmd != nil {
					cmd()
				}
			}
			if got := len(m.juice.landed); got != c.landed {
				t.Fatalf("landed %d, want %d", got, c.landed)
			}
			if sounds != c.wantSound {
				t.Fatalf("%d sounds, want %d", sounds, c.wantSound)
			}
			if c.flash == "" {
				if len(m.juice.flash) != 0 {
					t.Fatalf("flashing %v, want none", m.juice.flash)
				}
				return
			}
			for range flashTicks - 1 {
				m.juiceTick()
			}
			if !m.flashing(c.flash) {
				t.Fatalf("%s stopped flashing early", c.flash)
			}
			m.juiceTick()
			if m.flashing(c.flash) || m.juice.head != 0 {
				t.Fatalf("%s still flashing after %d ticks", c.flash, flashTicks)
			}
		})
	}
}

func TestLandedBadge(t *testing.T) {
	m := New(&fakeBE{}, t.TempDir())
	now := time.Now()
	m.now = func() time.Time { return now }
	if b := m.landedBadge(); b != "" {
		t.Fatalf("badge at 0: %q", b)
	}
	m.applyEvents(eventBatch{first: true, landed: []board.Event{{Time: now, Agent: "a", Kind: board.KindMerge}}})
	if b := ansi.Strip(m.landedBadge()); !strings.Contains(b, "1 landed today") {
		t.Fatalf("badge %q", b)
	}
	m.now = func() time.Time { return now.Add(24 * time.Hour) }
	if b := m.landedBadge(); b != "" {
		t.Fatalf("badge after midnight: %q", b)
	}
}

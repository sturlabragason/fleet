package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
)

func merged(agent, commit string) eventBatch {
	return eventBatch{landed: []board.Event{{Time: ghostNow, Agent: agent, Kind: board.KindMerge, Detail: commit}}}
}

// playCard runs backdrop ticks until the card on screen ends and returns
// the full redraws its frames asked for and the stripped frame at full reveal.
func playCard(t *testing.T, m *Model) (frames int, full string) {
	t.Helper()
	orig, d := m.now, time.Duration(0)
	m.now = func() time.Time { return orig().Add(d) }
	defer func() { m.now = orig }()
	for m.ghost.cards.cur != nil {
		if m.ghost.cards.frame == wipeFrames-1 && full == "" {
			full = ansi.Strip(m.View().Content)
		}
		d += frameEvery
		if m.Update(bgMsg{m.bg.gen}); !m.bg.tickOnly {
			frames++
		}
		if d > 2*cardHold {
			t.Fatal("the card never ended")
		}
	}
	return frames, full
}

func TestCardPlays(t *testing.T) {
	m := headerModel(t, Style{Ghost: true, Cards: true}, &board.Agent{Name: "ghost-header", Status: "idle"})
	if m.applyEvents(merged("ghost-header", "69d26878abcd")); m.ghost.cards.cur == nil {
		t.Fatal("a merge started no card")
	}
	first := ansi.Strip(m.View().Content)
	frames, full := playCard(t, m)
	t.Log("\n" + full)
	if frames != wipeFrames {
		t.Fatalf("%d full redraws, want %d (3 wipe steps and the end)", frames, wipeFrames)
	}
	for _, want := range append(bigType("LANDED", 2), "69d2687 · fleet/ghost-header · ghost-header") {
		if !strings.Contains(full, want) {
			t.Fatalf("full card lacks %q:\n%s", want, full)
		}
	}
	if strings.Contains(first, "fleet/ghost-header") {
		t.Fatal("the first wipe frame already showed the whole band")
	}
	if strings.Contains(ansi.Strip(m.View().Content), "▀▀▀▀") {
		t.Fatal("the card stayed after it ended")
	}
}

func TestCardQueue(t *testing.T) {
	m := headerModel(t, Style{Ghost: true, Cards: true})
	at := ghostNow
	m.now = func() time.Time { return at }
	m.applyEvents(merged("a", "1"))
	playCard(t, m)
	m.applyEvents(merged("b", "2"))
	m.applyEvents(merged("c", "3"))
	fail := board.Event{Time: at, Agent: "d", Kind: board.KindDoneCheck, Detail: "fail (exit 1, want 0)"}
	m.applyEvents(eventBatch{blocked: []board.Event{fail}})
	m.applyEvents(eventBatch{blocked: []board.Event{fail}}) // red shows once
	if m.ghost.cards.cur != nil || len(m.ghost.cards.queue) != 2 {
		t.Fatalf("inside the 20 s gap: %+v", m.ghost.cards)
	}
	at = at.Add(10 * time.Second)
	if m.cardTick(); m.ghost.cards.cur != nil {
		t.Fatal("a card showed 10 s after the last")
	}
	at = at.Add(11 * time.Second)
	if m.cardTick(); m.ghost.cards.cur == nil || m.ghost.cards.cur.kind != cardBlocked || m.ghost.cards.cur.info != "d · fail (exit 1, want 0)" {
		t.Fatalf("BLOCKED should go first: %+v", m.ghost.cards.cur)
	}
	playCard(t, m)
	at = at.Add(cardGap)
	m.cardTick()
	if c := m.ghost.cards.cur; c == nil || c.kind != cardLanded || c.n != 2 || c.info != "3 · fleet/c · c" {
		t.Fatalf("want LANDED x2 for c: %+v", c)
	}
}

// TestCardStill: under reduced motion a card is a header notice, no frames.
func TestCardStill(t *testing.T) {
	m := headerModel(t, Style{Ghost: true, Cards: true})
	m.SetStill(true)
	if m.applyEvents(merged("a", "abc")); m.ghost.cards.cur != nil {
		t.Fatal("reduced motion started card frames")
	}
	if h := ansi.Strip(m.header()); !strings.Contains(h, "LANDED · abc · fleet/a · a") {
		t.Fatalf("no notice in the header: %q", h)
	}
	for range noticeHold {
		m.cardTick()
	}
	if h := ansi.Strip(m.header()); strings.Contains(h, "LANDED ·") {
		t.Fatalf("the notice outstayed %d ticks: %q", noticeHold, h)
	}
}

// TestCardEndsWhenSwitchedOff: a card on screen ends when ghost or cards
// turn off, live.
func TestCardEndsWhenSwitchedOff(t *testing.T) {
	for _, s := range []Style{{}, {Ghost: true}} {
		m := headerModel(t, Style{Ghost: true, Cards: true})
		m.applyEvents(merged("a", "abc"))
		m.SetStyle(s)
		if strings.Contains(ansi.Strip(m.View().Content), "fleet/a") {
			t.Fatalf("%+v still draws the card", s)
		}
		if m.cardAdvance(); m.ghost.cards.cur != nil {
			t.Fatalf("%+v: the card stayed", s)
		}
	}
}

func TestBigType(t *testing.T) {
	for _, w := range cardWord {
		rows := bigType(w, 1)
		for _, r := range rows {
			if ansi.StringWidth(r) != len([]rune(r)) || ansi.StringWidth(r) != ansi.StringWidth(rows[0]) {
				t.Fatalf("%s: rows not one cell per glyph and equal width: %q", w, rows)
			}
			if strings.Trim(r, "▀▄█ ") != "" {
				t.Fatalf("%s: glyph outside ▀▄█: %q", w, r)
			}
		}
	}
}

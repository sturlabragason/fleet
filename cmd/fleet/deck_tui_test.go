package main

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/deck"
)

// The next card shows at once; the answer goes out behind it, and one that
// can't be delivered comes back at the end. Skip moves a card to the back.
func TestDeckModelKeys(t *testing.T) {
	type sent struct{ id, pick string }
	var got []sent
	fail := map[string]bool{"b": true}
	send := func(c deck.Card, pick, _ string) (string, error) {
		got = append(got, sent{c.ID, pick})
		if fail[c.ID] && pick != "skip" {
			return "", errors.New("user typing")
		}
		return c.Agent, nil
	}
	cards := []deck.Card{{ID: "a", Kind: deck.Question, Agent: "a"}, {ID: "b", Kind: deck.Question, Agent: "b"}, {ID: "c", Kind: deck.Question, Agent: "c"}}
	m := newDeckModel(cards, nil, send)
	press := func(k string) {
		t.Helper()
		cmd := m.key(k)
		if cmd != nil {
			m.Update(cmd())
		}
	}
	press("y") // a answered
	press("n") // b fails, back at the end
	press("s") // c skipped to the back
	ids := ""
	for _, c := range m.cards {
		ids += c.ID
	}
	if ids != "bc" || m.answered != 1 || len(got) != 3 || got[0] != (sent{"a", "yes"}) || got[1] != (sent{"b", "no"}) || got[2] != (sent{"c", "skip"}) {
		t.Fatalf("cards %q, answered %d, sent %v", ids, m.answered, got)
	}
	if cmd := m.key("q"); cmd == nil {
		t.Fatal("q with nothing in flight should quit")
	}
	m.pending = 1
	if cmd := m.key("q"); cmd != nil || !m.quitting {
		t.Fatal("q with an answer in flight waits for it")
	}
	if _, cmd := m.Update(deckSentMsg{c: cards[0], pick: "yes", to: "a"}); cmd == nil {
		t.Fatal("the last answer landing should quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("want tea.Quit")
	}
}

// The deck shows its first card before the slow part loads (it opened blank
// while the artifact host was asked about the saved pages), then adds the
// loaded cards it has not shown yet, never one answered meanwhile.
func TestDeckModelShowsCardsWhileLoading(t *testing.T) {
	send := func(c deck.Card, _, _ string) (string, error) { return c.Agent, nil }
	a := deck.Card{ID: "a", Kind: deck.Question, Agent: "a", Ask: "ship it?"}
	b := deck.Card{ID: "b", Kind: deck.Question, Agent: "b", Ask: "and this?"}
	p := deck.Card{ID: "p/x/1", Kind: deck.Page, Agent: "c", Ask: "pick one"}
	old := deck.Card{ID: "o", Kind: deck.Question, Agent: "o", Skipped: true}
	ps := deck.Card{ID: "p/x/2", Kind: deck.Page, Agent: "c", Skipped: true}
	called := false
	m := newDeckModel([]deck.Card{a, b, old}, func() ([]deck.Card, error) { called = true; return []deck.Card{a, b, p, old, ps}, nil }, send)
	if out := m.draw(); !strings.Contains(out, "ship it?") || !strings.Contains(out, "loading pages") {
		t.Fatalf("first frame should show the first card and that pages load:\n%s", out)
	}
	load := m.Init()
	if load == nil || called {
		t.Fatal("the slow load must run as a command after the first frame")
	}
	if cmd := m.key("y"); cmd != nil { // a answered before the load lands
		m.Update(cmd())
	}
	m.Update(load())
	ids := ""
	for _, c := range m.cards {
		ids += c.ID + " "
	}
	// b stays on screen; the new page card goes before the skipped ones.
	if ids != "b p/x/1 o p/x/2 " || m.loading {
		t.Fatalf("cards after load %q (loading %v)", ids, m.loading)
	}
	if out := m.draw(); strings.Contains(out, "loading") {
		t.Fatalf("loading should be gone:\n%s", out)
	}
}

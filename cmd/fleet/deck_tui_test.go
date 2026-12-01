package main

import (
	"errors"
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
	m := newDeckModel(cards, send)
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

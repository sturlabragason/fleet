package sidepane

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/page"
)

func TestDeckRows(t *testing.T) {
	q := deck.Card{ID: "q/a1/1", Kind: deck.Question, Agent: "a1", Ask: "merge now?", Since: now.Add(-time.Hour)}
	p := deck.Card{ID: "p/decide-x/pick", Kind: deck.Page, Agent: "a2", Page: "decide-x", Ask: "which db?",
		Options: []page.Option{{ID: "pg", Label: "Postgres"}, {ID: "my", Label: "MySQL"}}, Since: now}
	targets := func(rows []Row) (ts []string) {
		for _, r := range rows {
			for _, b := range r.Buttons {
				ts = append(ts, b.Target)
			}
		}
		return ts
	}
	tests := []struct {
		name, sel   string
		wantOpen    string   // the card drawn open
		wantButtons []string // its buttons
	}{
		{"none selected opens the top card", "", "merge now?", []string{"deck:y:q/a1/1", "deck:n:q/a1/1", "deck:s:q/a1/1", "agent:a1"}},
		{"a page card with no recommendation takes options and skip", p.ID, "which db?",
			[]string{"deck:1:" + p.ID, "deck:2:" + p.ID, "deck:s:" + p.ID, "agent:a2", "page:decide-x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rows := DeckRows(DeckIn{Cards: []deck.Card{q, p}, Sel: tc.sel, Now: now, Width: 60})
			var text []string
			for _, r := range rows {
				text = append(text, r.Text)
			}
			body := strings.Join(text, "\n")
			if !strings.Contains(body, "card ") || !strings.Contains(ansi.Strip(body), "│ "+tc.wantOpen) {
				t.Errorf("body:\n%s", body)
			}
			if got := targets(rows); !slices.Equal(got, tc.wantButtons) {
				t.Errorf("buttons %v, want %v", got, tc.wantButtons)
			}
		})
	}
	if rows := DeckRows(DeckIn{Loading: true, Now: now, Width: 60}); !strings.Contains(rows[0].Text, "loading pages") || !strings.Contains(rows[len(rows)-1].Text, "Nothing waits") {
		t.Errorf("empty deck: %+v", rows)
	}
	many := []deck.Card{q, p, {ID: "c", Since: now}, {ID: "d", Since: now}, {ID: "e", Since: now}}
	if rows := DeckRows(DeckIn{Cards: many, Sel: "e", Now: now, Width: 60}); !strings.Contains(rows[2].Text, "↑ 2 earlier") || rows[2].ID != p.ID {
		t.Errorf("open card far down: %+v", rows[2])
	}
	if k, id, ok := ParseDeckTarget(DeckKeys['y']); !ok || k != "y" || id != "" {
		t.Errorf("top-card key: %q %q %v", k, id, ok)
	}
}

func TestDeckRowsGroupsPagesFoldsOld(t *testing.T) {
	opts := []page.Option{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}
	cards := []deck.Card{
		{ID: "p/decide-y/1", Kind: deck.Page, Agent: "w1", Page: "decide-y", Ask: "first?", Options: opts, Recommend: "a", Since: now.Add(-time.Hour)},
		{ID: "p/decide-y/2", Kind: deck.Page, Agent: "w1", Page: "decide-y", Ask: "second? see https://x.test/plan", Options: opts, Since: now.Add(-time.Hour)},
		{ID: "q/w2/1", Kind: deck.Question, Agent: "w2", Ask: "ship it?", Since: now.Add(-2 * time.Hour)},
		{ID: "q/w3/1", Kind: deck.Question, Agent: "w3", Ask: "stale?", Since: now.Add(-4 * 24 * time.Hour)},
	}
	text := func(rows []Row) string {
		var ls []string
		for _, r := range rows {
			ls = append(ls, ansi.Strip(r.Text))
		}
		return strings.Join(ls, "\n")
	}
	hm := func(d time.Duration) string { return now.Add(d).Local().Format("15:04") }
	rows := DeckRows(DeckIn{Cards: cards, Sel: "q/w2/1", Now: now, Width: 80})
	got := text(rows)
	for _, want := range []string{hm(-time.Hour) + " · w1 · decide-y · 2 questions: first? · default: Alpha", "╭─ w2 asks · " + hm(-2*time.Hour), "… 1 older than 3 days"} {
		if !strings.Contains(got, want) {
			t.Errorf("deck lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "stale?") {
		t.Errorf("a card older than 3 days is folded:\n%s", got)
	}
	rows = DeckRows(DeckIn{Cards: cards, Sel: "p/decide-y/2", Old: true, Now: now, Width: 80})
	got = text(rows)
	if !strings.Contains(got, "1 of 2") || !strings.Contains(got, "2 of 2") || !strings.Contains(got, "stale?") {
		t.Errorf("an open page shows each of its questions; old shown on request:\n%s", got)
	}
	var links []string
	for _, r := range rows {
		for _, b := range r.Buttons {
			links = append(links, b.Target)
		}
	}
	for _, want := range []string{"agent:w1", "page:decide-y", "url:https://x.test/plan", "deck:1:p/decide-y/2"} {
		if !slices.Contains(links, want) {
			t.Errorf("open page lacks button %q: %v", want, links)
		}
	}
	if id := OpenCard(cards, "p/decide-y/2", false, now); id != "p/decide-y/1" {
		t.Errorf("OpenCard = %q, want the page's first card", id)
	}
	// deck.Order puts an old agent card before a fresh admiral ask: the
	// fold goes by each card's own age, and the keys answer what is drawn.
	mixed := []deck.Card{cards[3], {ID: "a/r1", Kind: deck.Ask, Ask: "fresh ask?", Since: now.Add(-time.Minute)}}
	if got := text(DeckRows(DeckIn{Cards: mixed, Now: now, Width: 80})); !strings.Contains(got, "fresh ask?") || strings.Contains(got, "stale?") {
		t.Errorf("a fresh ask after an old card is drawn, the old one folded:\n%s", got)
	}
	if id := OpenCard(mixed, "", false, now); id != "a/r1" {
		t.Errorf("OpenCard = %q, want the fresh ask drawn open, not the folded card", id)
	}
}

// The header counts the cards drawn, which the user can act on; folded
// older cards are counted apart, never as open (Sturla saw "2 open" over a
// pane with none drawn).
func TestDeckHeadCount(t *testing.T) {
	fresh := deck.Card{ID: "q/a1/1", Kind: deck.Question, Agent: "a1", Ask: "merge?", Since: now.Add(-time.Hour)}
	fresh2 := deck.Card{ID: "q/a2/1", Kind: deck.Question, Agent: "a2", Ask: "ship?", Since: now.Add(-2 * time.Hour)}
	stale := deck.Card{ID: "q/a3/1", Kind: deck.Question, Agent: "a3", Ask: "old?", Since: now.Add(-OldAfter - time.Hour)}
	tests := []struct {
		name   string
		cards  []deck.Card
		old    bool
		want   string
		absent string
	}{
		{"only older", []deck.Card{stale}, false, "0 open · 1 older", "card "},
		{"fresh and older", []deck.Card{fresh, fresh2, stale}, false, "card 1 of 2 · 1 older", "of 3"},
		{"older shown", []deck.Card{fresh, stale}, true, "card 1 of 2", "older ·"},
		{"none", nil, false, "0 open", "older"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			head := ansi.Strip(DeckRows(DeckIn{Cards: tc.cards, Old: tc.old, Now: now, Width: 80})[0].Text)
			if !strings.Contains(head, tc.want) || strings.Contains(head, tc.absent) {
				t.Errorf("head = %q, want %q and no %q", head, tc.want, tc.absent)
			}
		})
	}
}

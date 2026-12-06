package sidepane

import (
	"slices"
	"strings"
	"testing"
	"time"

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
		{"none selected opens the top card", "", "merge now?", []string{"deck:y:q/a1/1", "deck:n:q/a1/1", "deck:s:q/a1/1"}},
		{"a page card with no recommendation takes options and skip", p.ID, "which db?",
			[]string{"deck:1:" + p.ID, "deck:2:" + p.ID, "deck:s:" + p.ID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rows := DeckRows([]deck.Card{q, p}, tc.sel, false, now, 60)
			var text []string
			for _, r := range rows {
				text = append(text, r.Text)
			}
			body := strings.Join(text, "\n")
			if !strings.Contains(body, "2 open") || !strings.Contains(body, "  "+tc.wantOpen) {
				t.Errorf("body:\n%s", body)
			}
			if got := targets(rows); !slices.Equal(got, tc.wantButtons) {
				t.Errorf("buttons %v, want %v", got, tc.wantButtons)
			}
		})
	}
	if rows := DeckRows(nil, "", true, now, 60); !strings.Contains(rows[0].Text, "loading pages") || !strings.Contains(rows[len(rows)-1].Text, "Nothing waits") {
		t.Errorf("empty deck: %+v", rows)
	}
	many := []deck.Card{q, p, {ID: "c"}, {ID: "d"}, {ID: "e"}}
	if rows := DeckRows(many, "e", false, now, 60); !strings.Contains(rows[2].Text, "↑ 2 earlier") || rows[2].ID != p.ID {
		t.Errorf("open card far down: %+v", rows[2])
	}
	if k, id, ok := ParseDeckTarget(DeckKeys['y']); !ok || k != "y" || id != "" {
		t.Errorf("top-card key: %q %q %v", k, id, ok)
	}
}

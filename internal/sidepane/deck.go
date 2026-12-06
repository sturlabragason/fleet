package sidepane

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
)

// DeckView is the decision deck as a side pane (ADR-305): the cards of
// `fleet deck`, answered from the pane. cmd/fleet registers it, since its
// cards and answers need the fleet.
const DeckView = "deck"

// DeckTarget starts a deck row's target: deck:<key>:<card id>, where key is
// show (select the card), s (skip) or an answer key for deck.Pick. An empty
// card id is the card drawn open, for a key pressed with no card selected.
const DeckTarget = "deck:"

// DeckKeys are the deck view's keys with no card selected: they act on the
// card drawn open, the top one.
var DeckKeys = deckKeys("")

func deckKeys(id string) map[byte]string {
	keys := map[byte]string{}
	for _, k := range "yns12345" {
		keys[byte(k)] = DeckTarget + string(k) + ":" + id
	}
	return keys
}

// ParseDeckTarget splits a deck row's target into its key and card id.
func ParseDeckTarget(t string) (key, id string, ok bool) {
	rest, ok := strings.CutPrefix(t, DeckTarget)
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, ":")
}

// deckAbove is how many cards DeckRows draws above the open one.
const deckAbove = 2

// DeckRows draws cards one line each, the selected card (the top one when
// sel matches none) opened up: its question, context, options and answer
// buttons. loading says the saved pages are still being read.
func DeckRows(cards []deck.Card, sel string, loading bool, now time.Time, w int) []Row {
	head := fmt.Sprintf("%d open", len(cards))
	if loading {
		head += " · loading pages…"
	}
	rows := []Row{{Text: st.head.Render(head)}, {Text: st.dim.Render("j/k card · y yes · n no · s skip · 1-5 option")}}
	if len(cards) == 0 {
		return append(rows, Row{}, Row{Text: st.dim.Render("Nothing waits on you.")})
	}
	open := OpenCard(cards, sel)
	// Cards above the open one fold into a row that steps to the one just
	// above, so the open card's body never scrolls off the pane.
	start := max(open-deckAbove, 0)
	if start > 0 {
		prev := cards[start-1].ID
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  ↑ %d earlier", start)), ID: prev, Target: DeckTarget + "show:" + prev, Keys: deckKeys(prev)})
	}
	for i, c := range cards[start:] {
		i += start
		meta := c.Who() + " · " + board.Age(now.Sub(c.Since))
		if c.Skipped {
			meta += " · skipped"
		}
		row := Row{ID: c.ID, Target: DeckTarget + "show:" + c.ID, Keys: deckKeys(c.ID)}
		if i != open {
			row.Text = "  " + st.dim.Render(meta) + " " + oneLine(c.Ask)
			rows = append(rows, row)
			continue
		}
		row.Text = st.title.Render("● ") + st.warn.Render(meta+" · "+c.Kind)
		rows = append(rows, Row{}, row)
		rows = append(rows, deckCard(c, w)...)
		rows = append(rows, Row{})
	}
	return rows
}

// OpenCard is the index of the card DeckRows draws open: sel's, else the
// top one.
func OpenCard(cards []deck.Card, sel string) int {
	for i, c := range cards {
		if c.ID == sel {
			return i
		}
	}
	return 0
}

// deckCard is the open card's body: the question, its context, each option
// with its key and the answer buttons.
func deckCard(c deck.Card, w int) []Row {
	wrap := lipgloss.NewStyle().Width(max(w-4, 10))
	var rows []Row
	add := func(s string) {
		for l := range strings.Lines(s) {
			rows = append(rows, Row{Text: "  " + strings.TrimRight(l, "\n")})
		}
	}
	add(wrap.Render(oneLine(c.Ask)))
	if c.Context != "" {
		add(st.dim.Render(wrap.Render(oneLine(c.Context))))
	}
	key := func(k, label string) Button {
		return Button{Label: strings.TrimSpace(k + " " + label), Target: DeckTarget + k + ":" + c.ID}
	}
	for i, o := range c.Options {
		text := "  " + o.Label
		if o.ID == c.Recommend {
			text += st.dim.Render(" ← recommended (y)")
		}
		rows = append(rows, Row{Text: text, Buttons: []Button{key(fmt.Sprint(i+1), "")}})
	}
	var bs []Button
	if c.Kind != deck.Page || c.Recommend != "" {
		bs = append(bs, key("y", "yes"), key("n", "no"))
	}
	return append(rows, Row{Text: " ", Buttons: append(bs, key("s", "skip"))})
}

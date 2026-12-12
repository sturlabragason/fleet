package sidepane

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/feed"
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

// DeckOld is the target of the deck view's "N older" line: it shows or
// folds again the cards older than OldAfter.
const DeckOld = DeckTarget + "old:"

// deckGroups are the cards as the pane draws them (ADR-324): a page's cards
// as one group, every other card alone, in the cards' order.
func deckGroups(cards []deck.Card) [][]deck.Card {
	var out [][]deck.Card
	for _, c := range cards {
		if n := len(out); n > 0 && c.Page != "" && out[n-1][0].Page == c.Page {
			out[n-1] = append(out[n-1], c)
			continue
		}
		out = append(out, []deck.Card{c})
	}
	return out
}

// DeckRows draws cards one line each, a page's cards as one, newest first;
// the group of the selected card (the top one when sel matches none) is
// opened up: each question, its context, options, default and answer
// buttons, and buttons to the asking agent, its page and the links in it.
// Cards older than OldAfter fold into one line unless old is set. loading
// says the saved pages are still being read.
func DeckRows(cards []deck.Card, sel string, loading, old bool, now time.Time, w int) []Row {
	head := fmt.Sprintf("%d open", len(cards))
	if loading {
		head += " · loading pages…"
	}
	rows := []Row{{Text: st.head.Render(head)}, {Text: st.dim.Render("j/k card · y yes · n no · s skip · 1-5 option · → agent")}}
	if len(cards) == 0 {
		return append(rows, Row{}, Row{Text: st.dim.Render("Nothing waits on you.")})
	}
	recent, older := deckShown(cards, old, now)
	open := 0
	for i, g := range recent {
		if slices.ContainsFunc(g, func(c deck.Card) bool { return c.ID == sel }) {
			open = i
		}
	}
	// Cards above the open one fold into a row that steps to the one just
	// above, so the open card's body never scrolls off the pane.
	start := max(open-deckAbove, 0)
	if start > 0 {
		prev := recent[start-1][0].ID
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  ↑ %d earlier", start)), ID: prev, Target: DeckTarget + "show:" + prev, Keys: deckKeys(prev)})
	}
	for i, g := range recent[start:] {
		i += start
		c := g[0]
		row := Row{ID: c.ID, Target: DeckTarget + "show:" + c.ID, Keys: deckKeys(c.ID)}
		meta := stamp(c.Since, now) + " · " + c.Who()
		if c.Skipped {
			meta += " · skipped"
		}
		if i != open {
			row.Text = "  " + st.dim.Render(meta+" · ") + oneLine(deckSummary(g))
			rows = append(rows, row)
			continue
		}
		row.Text = st.title.Render("● ") + st.warn.Render(meta+" · "+c.Kind)
		rows = append(rows, Row{}, row)
		for n, c := range g {
			if len(g) > 1 {
				rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  %d of %d", n+1, len(g)))})
			}
			rows = append(rows, deckCard(c, w)...)
		}
		if bs := deckLinks(g); len(bs) > 0 {
			rows = append(rows, Row{Text: " ", Buttons: bs})
		}
		rows = append(rows, Row{})
	}
	if older > 0 && !old {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  … %d older than %d days (Enter shows them)", older, int(OldAfter.Hours()/24))), ID: DeckOld, Target: DeckOld})
	} else if old && older > 0 {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  fold the cards older than %d days", int(OldAfter.Hours()/24))), ID: DeckOld, Target: DeckOld})
	}
	return rows
}

// deckSummary is a group's line when closed: the question and its default;
// a page's first question and how many it holds.
func deckSummary(g []deck.Card) string {
	s := g[0].Ask
	if len(g) > 1 {
		s = fmt.Sprintf("%d questions: %s", len(g), s)
	}
	if d := deckDefault(g[0]); d != "" {
		s += " · default: " + d
	}
	return s
}

// deckDefault is the label of a card's recommended option.
func deckDefault(c deck.Card) string {
	for _, o := range c.Options {
		if o.ID == c.Recommend {
			return o.Label
		}
	}
	return c.Recommend
}

// deckLinks are a group's buttons to the asking agent's session, its page
// and the URLs in its text (panel targets, ADR-287).
func deckLinks(g []deck.Card) []Button {
	c := g[0]
	var bs []Button
	if c.Agent != "" && c.Agent != "deck" {
		bs = append(bs, Button{Label: "→ " + clip(c.Agent, 20), Target: "agent:" + c.Agent})
	}
	if c.Page != "" {
		bs = append(bs, Button{Label: "page", Target: "page:" + c.Page})
	}
	var text strings.Builder
	for _, c := range g {
		text.WriteString(c.Ask + "\n" + c.Context + "\n")
	}
	for _, l := range feed.Links(text.String()) {
		bs = append(bs, Button{Label: clip(oneLine(l.Label), 24), Target: "url:" + l.URL})
	}
	return bs
}

// deckShown are the groups DeckRows draws, and how many older than
// OldAfter it folds (none when old is set).
func deckShown(cards []deck.Card, old bool, now time.Time) ([][]deck.Card, int) {
	groups := deckGroups(cards)
	recent, older := splitOld(groups, func(g []deck.Card) time.Time { return g[0].Since }, now)
	if old {
		return groups, older
	}
	return recent, older
}

// OpenCard is the id of the first card of the group DeckRows draws open:
// sel's group, else the top one drawn; "" with none drawn.
func OpenCard(cards []deck.Card, sel string, old bool, now time.Time) string {
	groups, _ := deckShown(cards, old, now)
	for _, g := range groups {
		if slices.ContainsFunc(g, func(c deck.Card) bool { return c.ID == sel }) {
			return g[0].ID
		}
	}
	if len(groups) == 0 {
		return ""
	}
	return groups[0][0].ID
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

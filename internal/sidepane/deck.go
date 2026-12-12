package sidepane

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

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

// DeckIn is what DeckRows draws: the cards in deck order, the selected
// row's ID and the target being activated (Req.Pressed), whether the saved
// pages are still being read, and whether cards older than OldAfter show.
type DeckIn struct {
	Cards        []deck.Card
	Sel, Pressed string
	Loading, Old bool
	Now          time.Time
	Width        int
}

// DeckRows draws cards one dim line each, a page's cards as one, in deck
// order; the group of the selected card (the top one when Sel matches none)
// is the open card: a box with who asks, each question, its context, the
// options by key, what y, n and s answer, and buttons to the asking agent,
// its page and the links in it. A card being answered says so at once.
// Cards older than OldAfter fold into one line unless Old is set.
func DeckRows(in DeckIn) []Row {
	recent, older := deckShown(in.Cards, in.Old, in.Now)
	open := 0
	for i, g := range recent {
		if slices.ContainsFunc(g, func(c deck.Card) bool { return c.ID == in.Sel }) {
			open = i
		}
	}
	head := deckHead(len(recent), open, older, in.Old)
	if in.Loading {
		head += st.dim.Render(" · loading pages…")
	}
	rows := []Row{{Text: head}, {}}
	if len(in.Cards) == 0 {
		return append(rows, Row{Text: st.dim.Render("Nothing waits on you.")})
	}
	// Cards above the open one fold into a row that steps to the one just
	// above, so the open card's body never scrolls off the pane.
	start := max(open-deckAbove, 0)
	if start > 0 {
		prev := recent[start-1][0].ID
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  ↑ %d earlier", start)), ID: prev, Target: DeckTarget + "show:" + prev, Keys: deckKeys(prev)})
	}
	for i, g := range recent[start:] {
		if i+start == open {
			rows = append(rows, deckOpen(g, in)...)
			continue
		}
		c := g[0]
		meta := stamp(c.Since, in.Now) + " · " + c.Who()
		if c.Skipped {
			meta += " · skipped"
		}
		rows = append(rows, Row{Text: "  " + st.dim.Render(meta+" · "+oneLine(deckSummary(g))), ID: c.ID, Target: DeckTarget + "show:" + c.ID, Keys: deckKeys(c.ID)})
	}
	if older > 0 && !in.Old {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  … %d older than %d days (Enter shows them)", older, int(OldAfter.Hours()/24))), ID: DeckOld, Target: DeckOld})
	} else if in.Old && older > 0 {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  fold the cards older than %d days", int(OldAfter.Hours()/24))), ID: DeckOld, Target: DeckOld})
	}
	return rows
}

// deckHead counts the cards drawn, which are the ones the user can act on;
// the folded older ones are counted apart so the two numbers add up to the
// deck, and a card answered here has already left both.
func deckHead(shown, open, older int, old bool) string {
	head := st.dim.Render("0 open")
	if shown > 0 {
		head = st.head.Render(fmt.Sprintf("card %d of %d", open+1, shown))
	}
	if older > 0 && !old {
		head += st.dim.Render(fmt.Sprintf(" · %d older", older))
	}
	if shown > 0 {
		head += st.dim.Render(" · j/k next · click a line to open it")
	}
	return head
}

// deckAnswerKey says whether key answers a card, as against opening one
// (show) or folding the older ones (old).
func deckAnswerKey(key string) bool {
	return key == "y" || key == "n" || key == "s" || (len(key) == 1 && key[0] >= '1' && key[0] <= '9')
}

// deckOpen is the open card: group g in a box, with a blank line under it.
func deckOpen(g []deck.Card, in DeckIn) []Row {
	c := g[0]
	b := newBox(in.Width, st.link)
	title := st.head.Render(cmp.Or(c.Agent, "admiral")+" asks") + st.dim.Render(" · "+stamp(c.Since, in.Now)+deckNote(c))
	b.top(title, Row{ID: c.ID, Target: DeckTarget + "show:" + c.ID, Keys: deckKeys(c.ID)})
	key, id, _ := ParseDeckTarget(in.Pressed)
	for n, q := range g {
		b.blank()
		if len(g) > 1 {
			b.line(st.dim.Render(fmt.Sprintf("question %d of %d", n+1, len(g))), nil, "")
		}
		pressed := ""
		if deckAnswerKey(key) && (id == q.ID || (id == "" && n == 0)) {
			pressed = key
		}
		deckCard(b, q, pressed)
	}
	if bs := deckLinks(g); len(bs) > 0 {
		b.blank()
		b.line("", bs, "")
	}
	return append(b.end(), Row{})
}

// deckNote is what kind of card c is, for its title.
func deckNote(c deck.Card) string {
	switch {
	case c.Kind == deck.Page:
		return " · page " + c.Page
	case c.Kind == deck.Blocked:
		return " · blocked"
	case c.Skipped:
		return " · skipped before"
	}
	return ""
}

// deckSummary is a group's line when closed: the question and its default;
// a page's first question and how many it holds.
func deckSummary(g []deck.Card) string {
	s := g[0].Ask
	if len(g) > 1 {
		s = fmt.Sprintf("%d questions: %s", len(g), s)
	}
	if d := deckOption(g[0], g[0].Recommend); d != "" {
		s += " · default: " + d
	}
	return s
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

// deckCard is one question in the open card: the question, its context,
// each option by its key with the recommended one marked, and what y, n
// and s answer. pressed is the key being answered with: the card says it is
// sending that answer instead of offering the keys again.
func deckCard(b *box, c deck.Card, pressed string) {
	b.wrap(c.Ask, st.head)
	if c.Context != "" {
		b.wrap(c.Context, st.dim)
	}
	key := func(k, label string) Button {
		return Button{Label: strings.TrimSpace(k + " " + label), Target: DeckTarget + k + ":" + c.ID, On: k == pressed}
	}
	if len(c.Options) > 0 {
		b.blank()
	}
	picked, _ := deck.Pick(c, pressed)
	for i, o := range c.Options {
		tail := " " + o.Label
		if o.ID == c.Recommend {
			tail += st.warn.Render("  ★ recommended")
		}
		bt := key(fmt.Sprint(i+1), "")
		bt.On = bt.On || (pressed != "" && o.ID == picked)
		b.line("", []Button{bt}, tail)
	}
	b.blank()
	if pressed != "" {
		b.line(st.warn.Render("⧗ "+deckSending(c, pressed)), nil, "")
		return
	}
	arrow := func(bt Button) string { // lines the arrows up under the widest button
		return strings.Repeat(" ", len("skip")-len(bt.Label)+2) + st.dim.Render(" → ")
	}
	if c.Kind != deck.Page || c.Recommend != "" {
		yes, no := deckMeaning(c)
		y, n := key("y", "yes"), key("n", "no")
		b.line("", []Button{y}, arrow(y)+yes)
		b.line("", []Button{n}, arrow(n)+no)
	}
	sk := key("s", "skip")
	b.line("", []Button{sk}, arrow(sk)+"ask me later; it goes to the back")
}

// deckMeaning is what y and n send for card c, in deck.Pick's terms.
func deckMeaning(c deck.Card) (yes, no string) {
	who := cmp.Or(c.Agent, "the admiral")
	if c.Kind != deck.Page {
		return "tell " + who + " yes", "tell " + who + " no"
	}
	yes, no = deckOption(c, c.Recommend), "none of these; "+who+" rethinks"
	if len(c.Options) == 2 {
		other := c.Options[0].ID
		if other == c.Recommend {
			other = c.Options[1].ID
		}
		no = deckOption(c, other)
	}
	return yes, no
}

// deckSending is what the card says while key is being answered.
func deckSending(c deck.Card, key string) string {
	if key == "s" {
		return "skipping…"
	}
	return "sending: " + DeckAnswerText(c, key) + " …"
}

// DeckAnswerText is the answer key sends to card c, in words.
func DeckAnswerText(c deck.Card, key string) string {
	yes, no := deckMeaning(c)
	tell := "tell " + cmp.Or(c.Agent, "the admiral") + " "
	switch key {
	case "y":
		return strings.TrimPrefix(yes, tell)
	case "n":
		return strings.TrimPrefix(no, tell)
	}
	if pick, err := deck.Pick(c, key); err == nil {
		return deckOption(c, pick)
	}
	return key
}

// deckOption is the label of option id, else id.
func deckOption(c deck.Card, id string) string {
	for _, o := range c.Options {
		if o.ID == id {
			return o.Label
		}
	}
	return id
}

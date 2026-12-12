package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sidepane"
)

// The deck side pane (ADR-305): the cards of `fleet deck` in the side
// column, answered there. It is registered here because its cards and
// answers need the fleet; sidepaneRun binds it to one.
func init() {
	sidepane.Register(sidepane.View{Name: sidepane.DeckView, Title: "fleet deck",
		Line:     "the open questions to answer, one card at a time (fleet deck)",
		Defaults: sidepane.Config{Every: 5 * time.Second}, Keys: sidepane.DeckKeys,
		Rows: func(context.Context, sidepane.Req) ([]sidepane.Row, error) {
			return nil, errors.New("the deck pane runs only as `fleet sidepane run deck`")
		}})
}

// paneBinds give a view registered here its rows and its activation from
// the fleet; a view not in it uses the panels' activation.
var paneBinds = map[string]func(*fleet.Fleet, sidepane.View) (sidepane.View, sidepane.Activate){
	sidepane.DeckView:   bindDeck,
	sidepane.PanelsView: bindPanels,
}

func bindDeck(f *fleet.Fleet, v sidepane.View) (sidepane.View, sidepane.Activate) {
	d := &deckPane{f: f}
	v.Rows = func(ctx context.Context, r sidepane.Req) ([]sidepane.Row, error) {
		cards, loading, err := d.cards(ctx, r.Now)
		rows := sidepane.DeckRows(cards, r.Sel, loading, r.Now, r.Width)
		d.drawn(cards, r.Sel, rows)
		return rows, err
	}
	return v, d.act
}

// pageEvery is how often the pane asks the artifact host for the saved
// pages' cards; the questions are local and read on every draw.
const pageEvery = time.Minute

// deckPane is the deck pane's cards: the questions read on each draw, the
// page cards from the last background read, so a slow host never holds
// up a draw or a key.
type deckPane struct {
	f       *fleet.Fleet
	mu      sync.Mutex
	pages   []deck.Card
	at      time.Time
	loading bool
	open    string // the card drawn open, which a key with no card selected answers
	skipped string // a card just skipped while selected, until a draw drops the selection
}

// drawn records the card drawn open, and renames a just-skipped selected
// card's row so the session drops the selection and the next card opens.
func (d *deckPane) drawn(cards []deck.Card, sel string, rows []sidepane.Row) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open = ""
	if len(cards) > 0 {
		d.open = cards[sidepane.OpenCard(cards, sel)].ID
	}
	if d.skipped == "" {
		return
	}
	if sel != d.skipped {
		d.skipped = ""
		return
	}
	for i := range rows {
		if rows[i].ID == d.skipped {
			rows[i].ID += "#skipped"
		}
	}
}

// cards is the deck in deck order, and whether the pages are still being
// read for the first time.
func (d *deckPane) cards(ctx context.Context, now time.Time) ([]deck.Card, bool, error) {
	st, err := deck.Load(d.f.Home)
	if err != nil {
		return nil, false, err
	}
	d.mu.Lock()
	pages, first := d.pages, d.at.IsZero()
	if !d.loading && now.Sub(d.at) >= pageEvery {
		d.loading = true
		go d.readPages(ctx)
	}
	loading := d.loading && first
	d.mu.Unlock()
	return deck.Order(append(deck.Questions(d.f.Waits(now)), pages...), st), loading, nil
}

func (d *deckPane) readPages(ctx context.Context) {
	cards, err := d.f.DeckCards(ctx, time.Now())
	if err != nil {
		logx.For("sidepane").Warn("deck pages", "err", err)
	}
	var pages []deck.Card
	for _, c := range cards {
		if c.Kind == deck.Page {
			pages = append(pages, c)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil || pages != nil {
		d.pages = pages
	}
	d.at, d.loading = time.Now(), false
}

// act answers or skips the card a key, button or click names; show (a
// click or Enter on a card) says which keys it takes.
func (d *deckPane) act(ctx context.Context, target string) (string, error) {
	key, id, ok := sidepane.ParseDeckTarget(target)
	if !ok {
		return "", fmt.Errorf("not a deck target: %s", target)
	}
	now := time.Now()
	cards, _, err := d.cards(ctx, now)
	if err != nil {
		return "", err
	}
	if id == "" {
		d.mu.Lock()
		id = d.open
		d.mu.Unlock()
	}
	c, err := findDeckCard(cards, id)
	if err != nil {
		return "", err
	}
	switch key {
	case "show":
		return deckPaneHint(c), nil
	case "s":
		d.mu.Lock()
		d.skipped = c.ID
		d.mu.Unlock()
		return "skipped: " + c.Who(), deck.Skip(d.f.Home, c.ID, now)
	}
	pick, err := deck.Pick(c, key)
	if err != nil {
		return "", errors.New(deckPaneHint(c))
	}
	to, err := d.f.DeckAnswer(c, pick, "", now)
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.Who(), err)
	}
	logx.For("sidepane").Info("deck answer", "card", c.ID, "to", to)
	return "✓ sent to " + to, nil
}

// findDeckCard is the open card id; "" is none drawn.
func findDeckCard(cards []deck.Card, id string) (deck.Card, error) {
	for _, c := range cards {
		if c.ID == id {
			return c, nil
		}
	}
	if id == "" {
		return deck.Card{}, errors.New("nothing waits on you")
	}
	return deck.Card{}, errors.New("that card is gone (answered or withdrawn)")
}

// deckPaneHint is the keys card c takes in the pane.
func deckPaneHint(c deck.Card) string {
	if c.Kind == deck.Page && c.Recommend == "" {
		return fmt.Sprintf("no recommendation: press 1-%d, or s to skip", len(c.Options))
	}
	if len(c.Options) > 0 {
		return fmt.Sprintf("y yes · n no · 1-%d option · s skip", len(c.Options))
	}
	return "y yes · n no · s skip"
}

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
		d.mu.Lock()
		old := d.old
		d.mu.Unlock()
		rows := sidepane.DeckRows(sidepane.DeckIn{Cards: cards, Sel: r.Sel, Pressed: r.Pressed, Loading: loading, Old: old, Now: r.Now, Width: r.Width})
		d.drawn(cards, r.Sel, old, r.Now, rows)
		return rows, err
	}
	panel := panelAct(f)
	return v, func(ctx context.Context, target string) (string, error) {
		if _, _, ok := sidepane.ParseDeckTarget(target); ok {
			return d.act(ctx, target)
		}
		return panel(ctx, target) // a card's agent, page or link button (ADR-324)
	}
}

// pageEvery is how often the pane asks the artifact host for the saved
// pages' cards.
const pageEvery = time.Minute

// questionEvery is how often the pane reads the questions again. Reading
// them runs the todo store (a task process per query, about a second in
// all), so a draw uses the last read and a key never waits on it.
const questionEvery = 4 * time.Second

// sentFor is how long an answered card stays out of the pane, so it goes
// at once even before its agent or page drops it.
const sentFor = 2 * pageEvery

// deckPane is the deck pane's cards: the questions and the page cards from
// the last background read, so neither the todo store nor a slow host
// holds up a draw or a key.
type deckPane struct {
	f       *fleet.Fleet
	mu      sync.Mutex
	pages   []deck.Card
	at      time.Time
	loading bool
	qs      []deck.Card
	qAt     time.Time
	qBusy   bool
	sent    map[string]time.Time // cards answered here, hidden until sentFor passes
	open    string               // the card drawn open, which a key with no card selected answers
	old     bool                 // the cards older than sidepane.OldAfter are drawn
	skipped string               // a card just skipped while selected, until a draw drops the selection
}

// drawn records the card drawn open, and renames a just-skipped selected
// card's row so the session drops the selection and the next card opens.
func (d *deckPane) drawn(cards []deck.Card, sel string, old bool, now time.Time, rows []sidepane.Row) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open = sidepane.OpenCard(cards, sel, old, now)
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
	if d.qAt.IsZero() { // the first draw waits for the questions once
		d.mu.Unlock()
		d.readQuestions(now)
		d.mu.Lock()
	} else if !d.qBusy && now.Sub(d.qAt) >= questionEvery {
		d.qBusy = true
		go d.readQuestions(now)
	}
	pages, first := d.pages, d.at.IsZero()
	if !d.loading && now.Sub(d.at) >= pageEvery {
		d.loading = true
		go d.readPages(ctx)
	}
	loading := d.loading && first
	var cards []deck.Card
	for _, c := range append(slices.Clone(d.qs), pages...) {
		if at, ok := d.sent[c.ID]; !ok || now.Sub(at) > sentFor {
			cards = append(cards, c)
		}
	}
	d.mu.Unlock()
	return deck.Order(cards, st), loading, nil
}

// readQuestions reads the open questions and asks into the pane's cache.
func (d *deckPane) readQuestions(now time.Time) {
	qs := deck.Questions(d.f.Waits(now))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.qs, d.qAt, d.qBusy = qs, time.Now(), false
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
	if target == sidepane.DeckOld {
		d.mu.Lock()
		d.old = !d.old
		shown := d.old
		d.mu.Unlock()
		if shown {
			return "showing the older cards", nil
		}
		return "older cards folded", nil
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
	d.mu.Lock()
	if d.sent == nil {
		d.sent = map[string]time.Time{}
	}
	d.sent[c.ID] = now
	d.mu.Unlock()
	d.readQuestions(now)
	return "✓ sent to " + to + ": " + sidepane.DeckAnswerText(c, key), nil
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

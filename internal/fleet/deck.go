package fleet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/pages"
)

// DeckCards is the decision deck (ADR-245): the agents' open questions and
// blocks, and the cards of saved decide- pages nobody answered, in deck
// order. A saved page that is gone from the host, or got an answer there,
// is forgotten. Without the artifact companion the deck is the questions.
func (f *Fleet) DeckCards(ctx context.Context, now time.Time) ([]deck.Card, error) {
	cards := deck.Questions(f.Waits(now))
	pc, err := f.deckPageCards(ctx, now)
	cards = append(cards, pc...)
	open := map[string]bool{}
	for _, c := range cards {
		open[c.ID] = true
	}
	// Prune only after a full read: a card missing for an error is not done.
	var st deck.State
	if uerr := deck.Update(f.Home, func(s *deck.State) {
		if err == nil {
			s.Prune(open)
		}
		st = *s
	}); uerr != nil {
		return nil, errors.Join(err, uerr)
	}
	return deck.Order(cards, st), err
}

// DeckQuestions is the deck without the saved pages, in deck order. It
// reads no network, so the deck can show it at once while DeckCards asks
// the artifact host about the pages, which can take seconds.
func (f *Fleet) DeckQuestions(now time.Time) ([]deck.Card, error) {
	st, err := deck.Load(f.Home)
	if err != nil {
		return nil, err
	}
	return deck.Order(deck.Questions(f.Waits(now)), st), nil
}

func (f *Fleet) deckPageCards(ctx context.Context, now time.Time) ([]deck.Card, error) {
	saved, err := deck.Pages(f.Home)
	if len(saved) == 0 {
		return nil, err
	}
	list, lerr := pages.List(ctx)
	if ce := (*companion.Error)(nil); errors.As(lerr, &ce) {
		return nil, err
	}
	if lerr != nil {
		return nil, errors.Join(err, lerr)
	}
	st, serr := deck.Load(f.Home)
	errs := []error{err, serr}
	var out []deck.Card
	for _, s := range saved {
		if !s.Expired.IsZero() {
			out = append(out, f.expiredCards(s, st, now, &errs)...)
			continue
		}
		_, live := pages.Published(list, s.Brief.Page)
		answered := false
		if live {
			a, aerr := pages.AnsweredSince(ctx, s.Brief.Page, s.Published)
			if aerr != nil {
				errs = append(errs, aerr)
				continue
			}
			answered = a
		}
		if !live {
			if cur, _, ok := deck.FindPage(f.Home, s.Brief.Page); ok && !cur.Expired.IsZero() {
				// The sweep expired and deleted it after Pages read it (ADR-291).
				out = append(out, f.expiredCards(cur, st, now, &errs)...)
				continue
			}
		}
		if !live || answered {
			_, derr := deck.DropPage(f.Home, s.Brief.Page, now)
			errs = append(errs, derr)
			continue
		}
		out = append(out, deck.PageCards(s)...)
	}
	return out, errors.Join(errs...)
}

// expiredCards are the cards of a page fleet deleted unanswered (ADR-291):
// they stay on the deck until each is answered there, then the page is
// dropped.
func (f *Fleet) expiredCards(s deck.Saved, st deck.State, now time.Time, errs *[]error) []deck.Card {
	cards := deck.PageCards(s)
	for _, c := range cards {
		if _, done := st.Answered[c.ID]; !done {
			return cards
		}
	}
	_, err := deck.DropPage(f.Home, s.Brief.Page, now)
	*errs = append(*errs, err)
	return nil
}

// DeckAnswer hands the user's answer to the card's agent: steered in when it
// runs and fleet may type, else reported to the admiral like an untaken page
// answer (ADR-163). It returns where it went. Refused when the user is
// typing in the agent or it shows a prompt, so a deck answer never answers
// something else; the card stays.
func (f *Fleet) DeckAnswer(c deck.Card, pick, text string, now time.Time) (string, error) {
	msg := deck.Reply(c, pick, text)
	if c.Kind == deck.Ask {
		return f.deckAsk(c, msg, now)
	}
	to := c.Agent
	if _, perr := f.Pane(to); to == "" || perr != nil {
		if err := f.deckToAdmiral(c, msg); err != nil {
			return "", err
		}
		to = "the admiral"
	} else if err := f.deliverAnswer(to, msg); err != nil {
		return "", err
	}
	logx.For("deck").Info("answer delivered", "card", c.ID, "to", to)
	return to, deck.Answered(f.Home, c.ID, now)
}

// deliverAnswer steers the user's answer into a running agent: refused when
// fleet may not type there (the user is typing, ADR-158) or it shows a
// prompt, so an answer never answers something else.
func (f *Fleet) deliverAnswer(to, msg string) error {
	if why, code := f.SendBlock(to, true); why != "" {
		f.Intervene(to, board.KindSendRefused, code)
		return fmt.Errorf("not sent: %s", why)
	}
	if p, err := f.Prompting(to); err == nil && p != "" {
		return fmt.Errorf("not sent: %s is on a prompt; answer it in its pane", to)
	}
	if _, err := f.Deliver(to, msg, false, false); err != nil {
		return fmt.Errorf("deliver to %s: %w", to, err)
	}
	return nil
}

// deckAsk hands the answer to an admiral's open ask to that admiral and
// closes the item (ADR-260): the deck answered it.
func (f *Fleet) deckAsk(c deck.Card, msg string, now time.Time) (string, error) {
	box := mail.BoxOf(c.Admiral)
	m, err := f.Mail().ReportTo("deck", box, "question", msg)
	if err != nil {
		return "", fmt.Errorf("report deck answer: %w", err)
	}
	f.wakeBox(box, m.ID, "deck", "question", ReportLine("deck", "question", msg))
	admiral := cmp.Or(c.Admiral, "main")
	log := logx.For("deck")
	if _, err := f.DoneItem(admiral, "", c.Ref, "answered in fleet deck"); err != nil {
		log.Warn("close ask", "ref", c.Ref, "err", err)
	}
	log.Info("answer delivered", "card", c.ID, "to", box)
	return "admiral " + admiral, deck.Answered(f.Home, c.ID, now)
}

func (f *Fleet) deckToAdmiral(c deck.Card, msg string) error {
	from := c.Agent
	if from == "" {
		from = c.Page
	}
	return f.reportDeck(from, msg+" The agent was not running, so it came to you; hand it on or act on it.")
}

// reportDeck puts a deck answer in the admiral's inbox and wakes it.
func (f *Fleet) reportDeck(from, text string) error {
	m, err := f.Mail().ReportTo(from, mail.Admiral, "question", text)
	if err != nil {
		return fmt.Errorf("report deck answer: %w", err)
	}
	f.wakeBox(mail.Admiral, m.ID, from, "question", ReportLine(from, "question", text))
	return nil
}

// TakeDeckPage takes the decide-deck page's answer and hands each card's
// pick on with DeckAnswer; "Decide later" skips the card. A card that is no
// longer open (answered meanwhile) is left out; one that can't be delivered
// is reported to the admiral so the answer is not lost.
func (f *Fleet) TakeDeckPage(ctx context.Context, now time.Time) error {
	a, ok, err := pages.Take(ctx, deck.PageName)
	if err != nil || !ok {
		return err
	}
	// The host takes one Send a publish, so the keys are spent.
	var st deck.State
	if err := deck.Update(f.Home, func(s *deck.State) { st = *s; s.Keys = nil }); err != nil {
		return err
	}
	if _, ok := a.Text[page.Dismiss]; ok { // Close without action: the cards stay on the deck
		logx.For("deck").Info("deck page closed without action")
		return nil
	}
	cards, cerr := f.DeckCards(ctx, now)
	byID := map[string]deck.Card{}
	for _, c := range cards {
		byID[c.ID] = c
	}
	errs := []error{cerr}
	for key, id := range st.Keys {
		c, open := byID[id]
		pick, text := a.Choices[key], a.Text[key]
		if pick == "" && text == "" || !open && cerr == nil {
			continue
		}
		if !open { // the deck could not be read: keep the answer with the admiral
			errs = append(errs, f.reportDeck(deck.PageName, fmt.Sprintf(
				"The user answered deck card %s on the %s page: %q %q, but fleet could not read the deck to hand it on. Give it to the agent the card belongs to.",
				id, deck.PageName, pick, text)))
			continue
		}
		if pick == deck.Later && text == "" {
			errs = append(errs, deck.Skip(f.Home, id, now))
			continue
		}
		if pick == deck.Later {
			pick = ""
		}
		if _, err := f.DeckAnswer(c, pick, text, now); err != nil {
			errs = append(errs, f.deckToAdmiral(c, deck.Reply(c, pick, text)), deck.Answered(f.Home, id, now))
		}
	}
	return errors.Join(errs...)
}

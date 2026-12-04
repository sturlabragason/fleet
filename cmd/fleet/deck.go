package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/page"
)

const deckUsage = `usage: fleet deck | fleet deck ls [--json] | fleet deck answer <id> <y|n|1-5|option> ["text"] | fleet deck skip <id> | fleet deck publish`

// cmdDeck runs the decision deck (ADR-245): the agents' open questions as
// one queue, answered y/n/skip one card at a time.
func cmdDeck(f *fleet.Fleet, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	h := deckCmds[sub]
	if h == nil {
		return errors.New(deckUsage)
	}
	return h(f, args)
}

var deckCmds = map[string]func(*fleet.Fleet, []string) error{
	"":        deckRun,
	"ls":      deckLs,
	"answer":  deckAnswer,
	"skip":    deckSkip,
	"publish": deckPublish,
}

// deckLoad is the deck now; a part that can't be read is a warning.
func deckLoad(f *fleet.Fleet) ([]deck.Card, error) {
	cards, err := f.DeckCards(context.Background(), time.Now())
	if err != nil && cards != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		err = nil
	}
	return cards, err
}

// deckRun opens the deck in the terminal; piped, it lists the cards.
func deckRun(f *fleet.Fleet, args []string) error {
	if len(args) > 0 {
		return errors.New(deckUsage)
	}
	if !ttyOut() {
		return deckLs(f, nil)
	}
	// The questions are local; the saved pages need the artifact host, so
	// they load behind the first frame.
	cards, err := f.DeckQuestions(time.Now())
	if err != nil {
		return err
	}
	load := func() ([]deck.Card, error) { return f.DeckCards(context.Background(), time.Now()) }
	_, err = newProgram(newDeckModel(cards, load, deckSender(f))).Run()
	return err
}

func deckSender(f *fleet.Fleet) func(deck.Card, string, string) (string, error) {
	return func(c deck.Card, pick, text string) (string, error) {
		if pick == "skip" {
			return "", deck.Skip(f.Home, c.ID, time.Now())
		}
		return f.DeckAnswer(c, pick, text, time.Now())
	}
}

func deckLs(f *fleet.Fleet, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errors.New(deckUsage)
	}
	cards, err := deckLoad(f)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(cards)
	}
	if len(cards) == 0 {
		fmt.Println("deck empty: nothing waits on you")
	}
	now := time.Now()
	for _, c := range cards {
		skip := ""
		if c.Skipped {
			skip = " (skipped)"
		}
		fmt.Printf("%s\t%s\t%s%s\t%s\n", c.ID, deckWho(c), board.Age(now.Sub(c.Since)), skip, oneLine(c.Ask))
	}
	return nil
}

// deckFind is the open card with id.
func deckFind(f *fleet.Fleet, id string) (deck.Card, error) {
	cards, err := deckLoad(f)
	if err != nil {
		return deck.Card{}, err
	}
	for _, c := range cards {
		if c.ID == id {
			return c, nil
		}
	}
	return deck.Card{}, fmt.Errorf("no open card %q (fleet deck ls)", id)
}

func deckAnswer(f *fleet.Fleet, args []string) error {
	if len(args) < 2 {
		return errors.New(deckUsage)
	}
	c, err := deckFind(f, args[0])
	if err != nil {
		return err
	}
	pick, err := deck.Pick(c, args[1])
	if err != nil {
		return fmt.Errorf("%q: %w", args[1], err)
	}
	to, err := f.DeckAnswer(c, pick, strings.Join(args[2:], " "), time.Now())
	if err != nil {
		return err
	}
	fmt.Println("answered " + c.ID + " → " + to)
	return nil
}

func deckSkip(f *fleet.Fleet, args []string) error {
	if len(args) != 1 {
		return errors.New(deckUsage)
	}
	c, err := deckFind(f, args[0])
	if err != nil {
		return err
	}
	return deck.Skip(f.Home, c.ID, time.Now())
}

// deckPublish puts the first cards on the decide-deck page, over the last
// one; its Send comes back through the resident poll.
func deckPublish(f *fleet.Fleet, args []string) error {
	if len(args) > 0 {
		return errors.New(deckUsage)
	}
	out, n, err := publishDeck(context.Background(), f)
	if err != nil {
		return err
	}
	if n == 0 {
		fmt.Println("deck empty: nothing to publish")
		return nil
	}
	fmt.Print(out)
	return nil
}

// publishDeck publishes the deck page and returns what artifact printed
// and how many cards it shows; none is no page. A round (ADR-291) uses it.
func publishDeck(ctx context.Context, f *fleet.Fleet) (string, int, error) {
	// A Send on the page now live is void once it is replaced: hand it on first.
	if st, err := deck.Load(f.Home); err == nil && len(st.Keys) > 0 {
		if err := f.TakeDeckPage(ctx, time.Now()); err != nil {
			return "", 0, fmt.Errorf("hand on the last deck page's answer first: %w", err)
		}
	}
	cards, err := deckLoad(f)
	if err != nil || len(cards) == 0 {
		return "", 0, err
	}
	st, err := deck.Load(f.Home)
	if err != nil {
		return "", 0, err
	}
	round := st.Round%9999 + 1
	b, keys := deck.Brief(cards, round)
	if p := page.Check(b); len(p) > 0 {
		return "", 0, fmt.Errorf("deck page does not meet the page format: %s", strings.Join(p, "; "))
	}
	out, err := publishPage(ctx, b, true)
	if err != nil {
		return "", 0, err
	}
	return out, len(keys), deck.Update(f.Home, func(s *deck.State) { s.Keys, s.Round = keys, round })
}

func deckWho(c deck.Card) string {
	who := c.Agent
	if who == "" {
		who = "admiral"
	}
	if c.Page != "" {
		who += " · " + c.Page
	}
	return who
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

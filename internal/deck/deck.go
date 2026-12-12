// Package deck is the decision deck (ADR-245): every open question the
// agents put to the user, as one queue of cards answered one at a time with
// yes, no or skip. A card is an agent's open question or blocked report, or
// one decision card of a decide- page an agent published with `fleet page
// publish` or registered with `fleet page register` that nobody answered yet. Skip sends a card to the back; the
// agents keep working on their default meanwhile. The package is pure data
// plus its state files; internal/fleet reads the board and delivers answers.
package deck

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/waits"
)

// Later is the deck page's "Decide later", which skips a card.
const Later = page.Later

// PageName is the one page that shows the deck's cards in a browser.
const PageName = "decide-deck"

// Kinds of card.
const (
	Question = waits.Question
	Blocked  = waits.Blocked
	Page     = "page"
	// Ask is an admiral's open ask (ADR-164): an answer goes to that
	// admiral and closes the item (ADR-260).
	Ask = todo.Ask
)

// Card is one thing to decide.
type Card struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Agent     string        `json:"agent,omitempty"` // who gets the answer; "" is the admiral
	Ask       string        `json:"ask"`
	Context   string        `json:"context,omitempty"`
	Since     time.Time     `json:"since"`
	Page      string        `json:"page,omitempty"`
	Key       string        `json:"key,omitempty"` // the card's id on its page
	Options   []page.Option `json:"options,omitempty"`
	Recommend string        `json:"recommend,omitempty"`
	Skipped   bool          `json:"skipped,omitempty"`
	Admiral   string        `json:"admiral,omitempty"` // an Ask card's admiral
	Ref       string        `json:"ref,omitempty"`     // an Ask card's todo id
}

// Who is who asked: the agent, or "admiral", and the page a page card is on.
func (c Card) Who() string {
	who := cmp.Or(c.Agent, "admiral")
	if c.Page != "" {
		who += " · " + c.Page
	}
	return who
}

// Questions is a card for each open question or block in the waits list,
// and for each admiral's open ask.
func Questions(items []waits.Item) []Card {
	var out []Card
	for _, it := range items {
		if it.Kind == Ask && it.Ref != "" {
			out = append(out, Card{ID: "a/" + it.Ref, Kind: Ask, Ask: it.Ask, Since: it.Since, Admiral: it.Admiral, Ref: it.Ref})
			continue
		}
		if it.Agent == "" || (it.Kind != waits.Question && it.Kind != waits.Blocked) {
			continue
		}
		out = append(out, Card{
			ID:    fmt.Sprintf("q/%s/%d", it.Agent, it.Since.Unix()),
			Kind:  it.Kind,
			Agent: it.Agent,
			Ask:   it.Ask,
			Since: it.Since,
		})
	}
	return out
}

// PageCards is a card for each decision on a saved page.
func PageCards(s Saved) []Card {
	var out []Card
	for _, d := range s.Brief.Decisions {
		out = append(out, Card{
			ID:        "p/" + s.Brief.Page + "/" + d.ID,
			Kind:      Page,
			Agent:     s.Author,
			Ask:       d.Question,
			Context:   d.Context,
			Since:     s.Published,
			Page:      s.Brief.Page,
			Key:       d.ID,
			Options:   d.Options,
			Recommend: d.Recommend,
		})
	}
	return out
}

// Order drops the answered cards and puts the rest in the order to decide:
// the never-skipped newest first (ADR-324; a page's cards share a time, so
// they stay together), an agent's card before the admiral's own
// asks (an agent may be stopped on it; an ask is not, and asks pile up),
// then the skipped in the order skipped.
func Order(cards []Card, st State) []Card {
	var out []Card
	for _, c := range cards {
		if _, done := st.Answered[c.ID]; done {
			continue
		}
		_, c.Skipped = st.Skipped[c.ID]
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b Card) int {
		switch {
		case a.Skipped != b.Skipped:
			if a.Skipped {
				return 1
			}
			return -1
		case a.Skipped:
			return st.Skipped[a.ID].Compare(st.Skipped[b.ID])
		case (a.Kind == Ask) != (b.Kind == Ask):
			if a.Kind == Ask {
				return 1
			}
			return -1
		}
		return cmp.Or(b.Since.Compare(a.Since), strings.Compare(a.ID, b.ID))
	})
	return out
}

// ErrPick is a key the card can't take: y on a page card with no
// recommendation, or an option it doesn't have.
var ErrPick = errors.New("not an answer to this card")

// Pick resolves a key to the answer it stands for. On a question card y and
// n are yes and no. On a page card y is the recommended option, n the other
// option of a two-option card (else "no" to the recommendation), 1-5 that
// option, and an option id itself.
func Pick(c Card, key string) (string, error) {
	if c.Kind != Page {
		switch key {
		case "y", "yes":
			return "yes", nil
		case "n", "no":
			return "no", nil
		}
		return "", ErrPick
	}
	switch {
	case key == "y" && c.Recommend != "":
		return c.Recommend, nil
	case key == "n" && c.Recommend != "" && len(c.Options) == 2:
		if c.Options[0].ID == c.Recommend {
			return c.Options[1].ID, nil
		}
		return c.Options[0].ID, nil
	case key == "n" && c.Recommend != "":
		return "no", nil
	case len(key) == 1 && key[0] >= '1' && int(key[0]-'0') <= len(c.Options):
		return c.Options[key[0]-'1'].ID, nil
	}
	for _, o := range c.Options {
		if o.ID == key {
			return o.ID, nil
		}
	}
	return "", ErrPick
}

// Reply is the message the asking agent gets for pick (from Pick) and text,
// free text that adds to or overrides the pick. It names the deck, so a page
// card's agent stops waiting on that card's Send.
func Reply(c Card, pick, text string) string {
	ans := pick
	if c.Kind == Page {
		ans = optionText(c, pick)
	}
	if text != "" {
		ans = strings.TrimSpace(ans + " " + fmt.Sprintf("%q", text))
	}
	if c.Kind == Page {
		return fmt.Sprintf("The user answered card %s of your page %s in fleet deck: %s. Take it as that card's answer; the page's Send may not come for it. (%s)",
			c.Key, c.Page, ans, short(c.Ask))
	}
	if c.Kind == Ask {
		return fmt.Sprintf("The user answered your open ask [%s] in fleet deck: %s. Fleet closed the item; act on the answer. (%s)", c.Ref, ans, short(c.Ask))
	}
	return fmt.Sprintf("The user answered your %s in fleet deck: %s. (%s)", c.Kind, ans, short(c.Ask))
}

func optionText(c Card, pick string) string {
	for _, o := range c.Options {
		if o.ID == pick {
			return o.ID + " (" + o.Label + ")"
		}
	}
	if pick == "no" && c.Recommend != "" {
		return "no to the recommended " + c.Recommend + "; ask again with other options"
	}
	if pick == page.Reject {
		return "reject: none of the options, do nothing about it"
	}
	return pick
}

// short is the question quoted back, cut to a line.
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 100 {
		s = string(r[:99]) + "…"
	}
	return "Q: " + s
}

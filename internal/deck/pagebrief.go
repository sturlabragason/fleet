package deck

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/page"
)

// MaxPageCards is how many cards one deck page shows: the host takes 16
// answer keys a page (ADR-197), one is Close without action (ADR-278), and
// the rest wait for the next publish.
const MaxPageCards = 15

// Brief is the decide-deck page for the first MaxPageCards cards, the
// round it is, and the card id each answer key stands for. A question card
// gets yes and no with "Decide later" preselected, which skips it; a page
// card keeps its options and recommendation.
func Brief(cards []Card, round int) (page.Brief, map[string]string) {
	if len(cards) > MaxPageCards {
		cards = cards[:MaxPageCards]
	}
	keys := map[string]string{}
	b := page.Brief{
		Page:  PageName,
		Kind:  "decision",
		Round: round,
		Title: fmt.Sprintf("%d open questions from your agents, newest first", len(cards)),
		Summary: page.Summary{
			Answer: "Answer what you can. Decide later sends a card to the back of the deck; the agent keeps working on its default.",
		},
		Confidence: &page.Confidence{Level: "high", Basis: "the agents' own open question reports and unanswered decision pages [1]"},
		Sources:    []page.Source{{ID: 1, Title: "fleet deck", Quote: "open question and blocked reports on the board, and decide- pages nobody answered"}},
	}
	for i, c := range cards {
		key := fmt.Sprintf("c%d", i+1)
		keys[key] = c.ID
		b.Decisions = append(b.Decisions, decision(key, c))
	}
	return b, keys
}

func decision(key string, c Card) page.Decision {
	q, rest := cutWords(plain(c.Ask), 30)
	ctx := strings.TrimSpace(rest + " " + plain(c.Context))
	ctx, _ = cutWords(ctx, 60)
	d := page.Decision{ID: key, Group: cmp.Or(c.Agent, "admiral"), Question: q, Context: ctx}
	if c.Kind != Page {
		d.Options = []page.Option{
			{ID: "yes", Label: "Yes", Consequence: "The agent goes ahead as it asked."},
			{ID: "no", Label: "No", Consequence: "The agent does not, and keeps its default."},
		}
		d.Why = "Only the agent knows its default; use the text box for anything but yes or no."
		return d
	}
	d.Recommend = c.Recommend
	for _, o := range c.Options {
		o.Consequence, o.Cost, o.Risk = cmp.Or(plain(o.Consequence), "The agent gave no detail."), plain(o.Cost), plain(o.Risk)
		d.Options = append(d.Options, o)
	}
	if d.Recommend == "" {
		d.Why = "The agent gave no recommendation."
	}
	return d
}

// plain keeps an agent's text from reading as a [n] cite on the page.
func plain(s string) string {
	return strings.NewReplacer("[", "(", "]", ")").Replace(s)
}

// cutWords is the first n words of s and the rest.
func cutWords(s string, n int) (string, string) {
	w := strings.Fields(s)
	if len(w) <= n {
		return strings.Join(w, " "), ""
	}
	return strings.Join(w[:n-1], " ") + " …", "… " + strings.Join(w[n-1:], " ")
}

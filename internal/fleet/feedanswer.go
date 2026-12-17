package fleet

import (
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
)

// FeedFrom is who a "For you" card's answer comes from in the admiral's
// inbox (ADR-345).
const FeedFrom = "for-you"

// FeedQuote is the answer to card c as the admiral or agent reads it: the
// card quoted under a [re For you card …] header (ADR-189's format), then
// the answer.
func FeedQuote(c feed.Card, answer string) string {
	ref := "For you card " + c.ID
	if c.From != "" {
		ref += " from " + c.From
	}
	text := c.Title
	if len(c.Actions) > 0 {
		text = feed.ActionMark + " " + strings.Join(c.Actions, "\n"+feed.ActionMark+" ")
	}
	return Quotable{Ref: ref, T: c.T, Text: text}.Quote() + strings.TrimSpace(answer)
}

// FeedAnswer hands the user's answer to a "For you" card on (ADR-345): to
// the agent whose turn made the card when it runs and fleet may type
// there, else to the main admiral as a report from FeedFrom, which wakes
// it the way a deck answer to its ask does (ADR-260). It marks the card
// answered and returns where the answer went.
func (f *Fleet) FeedAnswer(c feed.Card, answer string, now time.Time) (string, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", fmt.Errorf("nothing typed; not sent")
	}
	msg := FeedQuote(c, answer)
	to := "the admiral"
	if f.feedAgentUp(c.From) {
		if err := f.deliverAnswer(c.From, msg); err != nil {
			return "", err
		}
		to = c.From
	} else {
		m, err := f.Mail().ReportTo(FeedFrom, mail.Admiral, "question", msg)
		if err != nil {
			return "", fmt.Errorf("report card answer: %w", err)
		}
		line := ReportLine(FeedFrom, "question", "the user answered card "+c.ID+": "+oneLine(answer))
		f.wakeBox(mail.Admiral, m.ID, FeedFrom, "question", line)
	}
	logx.For("feed").Info("answer delivered", "card", c.ID, "to", to)
	if _, err := feed.Answer(f.Home, c.ID, answer, now); err != nil {
		return to, fmt.Errorf("sent to %s, but the card is not marked: %w", to, err)
	}
	return to, nil
}

// feedAgentUp reports whether name is an agent with a pane to answer in.
func (f *Fleet) feedAgentUp(name string) bool {
	if name == "" {
		return false
	}
	_, err := f.Pane(name)
	return err == nil
}

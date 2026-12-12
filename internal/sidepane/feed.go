package sidepane

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/logx"
)

// FeedTarget starts a feed card's target (ADR-324): feed:<op>:<card id>,
// op show (select and read), x (swipe away), o (open its first link) or u
// (bring back the card swiped last; no id).
const FeedTarget = "feed:"

// FeedUndo is the view key that brings back the last swiped card.
const FeedUndo = FeedTarget + "u:"

// ParseFeedTarget splits a feed target into its op and card id.
func ParseFeedTarget(t string) (op, id string, ok bool) {
	rest, ok := strings.CutPrefix(t, FeedTarget)
	if !ok {
		return "", "", false
	}
	op, id, _ = strings.Cut(rest, ":")
	return op, id, true
}

// feedCards is how many cards the block draws; older ones fold into a
// count until newer ones are swiped.
const feedCards = 6

// feedAsks is how many asks a card shows until selected.
const feedAsks = 2

// feedBody is how many lines of its reply a selected card shows.
const feedBody = 10

// feedBlock is the notification cards above the todos: newest first, an
// action card's asks drawn out, a routine (FYI) card one dim line until
// selected. Nothing at all while there are no cards and none to undo.
func feedBlock(home string, sel string, now time.Time, width int) []Row {
	cards, swiped, err := feed.List(home)
	if err != nil {
		logx.For("sidepane").Warn("feed", "err", err)
		return []Row{{Text: st.head.Render("▸ For you") + st.dim.Render(" · "+clip(err.Error(), max(width-14, 10)))}, {}}
	}
	if len(cards) == 0 && swiped == 0 {
		return nil
	}
	unread := 0
	for _, c := range cards {
		if c.Seen.IsZero() {
			unread++
		}
	}
	head := fmt.Sprintf(" · %d new · x read", unread)
	if swiped > 0 {
		head += " · u undo"
	}
	rows := []Row{{Text: st.head.Render("▸ For you") + st.dim.Render(head)}}
	for i, c := range cards {
		if i == feedCards {
			rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  … %d older; swipe newer ones to see them", len(cards)-i))})
			break
		}
		id := FeedTarget + c.ID
		if sel == id && c.Seen.IsZero() {
			if err := feed.Seen(home, c.ID, now); err != nil {
				logx.For("sidepane").Warn("feed seen", "err", err)
			}
		}
		rows = append(rows, feedCard(c, sel == id, now, width)...)
	}
	return append(rows, Row{})
}

// feedCard is one card: its head (marker, time, title, the ✕ that swipes
// it), the asks, the body when selected, and its links as buttons.
func feedCard(c feed.Card, open bool, now time.Time, width int) []Row {
	t := func(op string) string { return FeedTarget + op + ":" + c.ID }
	swipe := t("x")
	keys := map[byte]string{'x': swipe, 'd': swipe, DelKey: swipe, 'o': t("o"), 'u': FeedUndo}
	mark := st.dim.Render("○ ")
	if c.Seen.IsZero() {
		mark = st.title.Render("● ")
	}
	when := c.T.Local().Format("15:04")
	if now.Sub(c.T) > 20*time.Hour {
		when = c.T.Local().Format("Mon 15:04")
	}
	title := oneLine(c.Title)
	text := st.head.Render(title)
	if len(c.Actions) == 0 {
		text = st.dim.Render(title)
	}
	head := Row{Text: mark + st.dim.Render(when+" ") + clip(text, max(width-14, 10)), ID: FeedTarget + c.ID,
		Target: t("show"), Keys: keys, Buttons: []Button{{Label: "✕", Target: swipe}}}
	rows := []Row{head}
	wrap := lipgloss.NewStyle().Width(max(width-4, 10))
	for i, a := range c.Actions {
		if i == feedAsks && !open {
			rows = append(rows, Row{Text: "  " + st.dim.Render(fmt.Sprintf("+%d more; select the card", len(c.Actions)-i))})
			break
		}
		for l := range strings.Lines(wrap.Render(feed.ActionMark + " " + oneLine(a))) {
			rows = append(rows, Row{Text: "  " + st.warn.Render(strings.TrimRight(l, "\n"))})
		}
	}
	if open {
		n := 0
		for _, l := range markdown(c.Body) {
			for w := range strings.Lines(wrap.Render(oneLine(l))) {
				if n++; n <= feedBody {
					rows = append(rows, Row{Text: "  " + st.dim.Render(strings.TrimRight(w, "\n"))})
				}
			}
		}
		if n > feedBody {
			rows = append(rows, Row{Text: "  " + st.dim.Render(fmt.Sprintf("… %d more lines in the admiral pane", n-feedBody))})
		}
	}
	if len(c.Links) > 0 && (open || len(c.Actions) > 0) {
		var bs []Button
		for _, l := range c.Links {
			bs = append(bs, Button{Label: clip(oneLine(l.Label), 24), Target: "url:" + l.URL})
		}
		rows = append(rows, Row{Text: " ", Buttons: bs})
	}
	return rows
}

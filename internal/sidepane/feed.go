package sidepane

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/logx"
)

// FeedTarget starts a feed card's target (ADR-324): feed:<op>:<card id>,
// op go (mark read and show the session behind it), x (swipe away), o (open
// its first link), f<n> (open its n-th file), u (bring back the card swiped
// last; no id), or an answer (ADR-345): r (the text typed through
// InputTarget), y (yes to the ask's default) or n (no).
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
	cards, old := splitOld(cards, func(c feed.Card) time.Time { return c.T }, now)
	for i, c := range cards {
		if i == feedCards {
			rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  … %d older; swipe newer ones to see them", len(cards)-i))})
			break
		}
		id := FeedTarget + c.ID
		open := sel == id || strings.HasPrefix(sel, id+feedPart)
		if open && c.Seen.IsZero() {
			if err := feed.Seen(home, c.ID, now); err != nil {
				logx.For("sidepane").Warn("feed seen", "err", err)
			}
		}
		rows = append(rows, feedCard(c, open, now, width)...)
	}
	if old > 0 {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("  … %d older than %d days", old, int(OldAfter.Hours()/24)))})
	}
	return append(rows, Row{})
}

// OldAfter is the age past which the feed and the deck pane fold a card
// into one "N older" line (ADR-324).
const OldAfter = 3 * 24 * time.Hour

// splitOld is xs without the items older than OldAfter, in their order,
// and how many it left out.
func splitOld[T any](xs []T, at func(T) time.Time, now time.Time) ([]T, int) {
	var out []T
	for _, x := range xs {
		if now.Sub(at(x)) <= OldAfter {
			out = append(out, x)
		}
	}
	return out, len(xs) - len(out)
}

// stamp is a card's time: "15:04" today, "Jan 2 15:04" before.
func stamp(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2 15:04")
}

// feedWho is who a card comes from: the admiral, and the agents its wake
// reported on.
func feedWho(c feed.Card) string {
	if len(c.Agents) == 0 {
		return "admiral"
	}
	return "admiral ← " + strings.Join(c.Agents, ", ")
}

// feedCard is one card: its head (marker, time, title, the ✕ that swipes
// it), the asks, the body when selected, and its links as buttons.
func feedCard(c feed.Card, open bool, now time.Time, width int) []Row {
	t := func(op string) string { return FeedTarget + op + ":" + c.ID }
	swipe := t("x")
	keys := map[byte]string{'x': swipe, 'd': swipe, DelKey: swipe, 'o': t("o"), 'u': FeedUndo, 'r': InputTarget + t("r")}
	if quick(c) {
		keys['y'], keys['n'] = t("y"), t("n")
	}
	mark := st.dim.Render("○ ")
	switch {
	case !c.Answered.IsZero():
		mark = st.ok.Render("✓ ")
	case c.Seen.IsZero():
		mark = st.title.Render("● ")
	}
	title := oneLine(c.Title)
	text := st.head.Render(title)
	if len(c.Actions) == 0 {
		text = st.dim.Render(title)
	}
	meta := stamp(c.T, now) + " · " + feedWho(c) + " · "
	head := Row{ID: FeedTarget + c.ID, Target: t("go"), Keys: keys, Buttons: []Button{{Label: "✕", Target: swipe}}}
	bs := feedButtons(c)
	if open {
		return feedOpen(c, head, meta, width, now)
	}
	head.Text = mark + st.dim.Render(meta) + clip(text, max(width-8-len([]rune(meta)), 10))
	rows := []Row{head}
	wrap := lipgloss.NewStyle().Width(max(width-4, 10))
	ask := askStyle(c)
	for i, a := range c.Actions {
		if i == feedAsks {
			rows = append(rows, Row{Text: "  " + st.dim.Render(fmt.Sprintf("+%d more; select the card", len(c.Actions)-i))})
			break
		}
		for l := range strings.Lines(wrap.Render(feed.ActionMark + " " + oneLine(a))) {
			rows = append(rows, Row{Text: "  " + ask.Render(strings.TrimRight(l, "\n"))})
		}
	}
	if a := feedAnswered(c, now); a != "" {
		rows = append(rows, Row{Text: "  " + st.ok.Render(clip(a, max(width-4, 10)))})
	} else if len(c.Actions) > 0 {
		bs = append(answerButtons(c), bs...)
	}
	if len(bs) > 0 {
		rows = append(rows, Row{Text: " ", Buttons: bs})
	}
	return rows
}

// feedPart joins a card's row ID and the ID of one of its link rows.
const feedPart = "#"

// quick reports whether card c offers yes and no: its ask takes a default
// and the user has not answered it.
func quick(c feed.Card) bool { return c.Default() && c.Answered.IsZero() }

// askStyle is how card c's asks show: dimmed once the user answered it.
func askStyle(c feed.Card) style {
	if c.Answered.IsZero() {
		return st.warn
	}
	return st.dim
}

// answerButtons answer card c (ADR-345): reply, and yes and no when quick.
func answerButtons(c feed.Card) []Button {
	t := func(op string) string { return FeedTarget + op + ":" + c.ID }
	bs := []Button{{Label: "↩ reply", Target: InputTarget + t("r")}}
	if quick(c) {
		bs = append(bs, Button{Label: "yes", Target: t("y")}, Button{Label: "no", Target: t("n")})
	}
	return bs
}

// feedAnswered is the line an answered card shows, "" while it is not.
func feedAnswered(c feed.Card, now time.Time) string {
	if c.Answered.IsZero() {
		return ""
	}
	return "✓ you, " + stamp(c.Answered, now) + ": " + oneLine(c.Answer)
}

// feedOpen is the selected card in a box, as the deck draws its open card:
// the title on the border, every ask, the reply's first feedBody lines, the
// answer or its buttons, and its links, files and agents one a row, so j/k
// reach them as well as a click (ADR-345).
func feedOpen(c feed.Card, head Row, meta string, width int, now time.Time) []Row {
	b := newBox(width, st.link)
	b.top(st.dim.Render(meta)+st.head.Render(oneLine(c.Title)), head)
	if len(c.Actions) > 0 {
		b.blank()
	}
	ask := askStyle(c)
	for _, a := range c.Actions {
		b.wrap(feed.ActionMark+" "+a, ask)
	}
	var body []string
	for _, l := range markdown(c.Body) {
		for w := range strings.Lines(lipgloss.NewStyle().Width(b.inner).Render(oneLine(l))) {
			body = append(body, strings.TrimRight(w, "\n"))
		}
	}
	if len(body) > 0 {
		b.blank()
	}
	for i, l := range body {
		if i == feedBody {
			b.line(st.dim.Render(fmt.Sprintf("… %d more lines in the admiral pane", len(body)-i)), nil, "")
			break
		}
		b.line(st.dim.Render(l), nil, "")
	}
	b.blank()
	if a := feedAnswered(c, now); a != "" {
		b.wrap(a, st.ok)
	}
	keys := "r reply"
	if quick(c) {
		keys += " · y yes · n no"
	}
	b.line("", answerButtons(c), st.dim.Render(" "+keys))
	for i, l := range feedLinks(c) {
		b.target(st.link.Render(l.Label), Row{ID: head.ID + feedPart + strconv.Itoa(i), Target: l.URL, Keys: head.Keys})
	}
	return append(b.end(), Row{})
}

// feedLinks are a card's links, files and agents as targets: a URL, a
// file opened like one, an agent shown (ADR-287 kinds).
func feedLinks(c feed.Card) []feed.Link {
	var out []feed.Link
	for _, l := range c.Links {
		out = append(out, feed.Link{Label: "↗ " + oneLine(l.Label), URL: "url:" + l.URL})
	}
	for i, p := range c.Files {
		out = append(out, feed.Link{Label: "▤ " + filepath.Base(p), URL: fmt.Sprintf("%sf%d:%s", FeedTarget, i, c.ID)})
	}
	for _, n := range append(slices.Clone(c.Agents), c.Mentions...) {
		out = append(out, feed.Link{Label: "→ " + n, URL: "agent:" + n})
	}
	return out
}

// feedButtons are a card's links and result files as buttons.
func feedButtons(c feed.Card) []Button {
	var bs []Button
	for _, l := range c.Links {
		bs = append(bs, Button{Label: clip(oneLine(l.Label), 24), Target: "url:" + l.URL})
	}
	for i, p := range c.Files {
		bs = append(bs, Button{Label: clip(filepath.Base(p), 24), Target: fmt.Sprintf("%sf%d:%s", FeedTarget, i, c.ID)})
	}
	return bs
}

package ui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
)

// Kinetic title cards (ADR-342): the one event that matters right now --
// work LANDED on main, an agent BLOCKED on its done-check, a QUOTA window
// past 95 % -- in big block type across the wall. A card wipes in over 4
// frames at 12 fps, holds to about 1.4 s and goes; at most one per 20 s,
// and events in that window coalesce into the next card. The frame timer
// starts with a card and stops when it ends: no timer runs between cards.
// Under reduced motion the card is a one-line notice in the header instead.
// Cards need m.style.Ghost and m.style.Cards.

type cardKind int

// Card kinds, by the priority a queue pops them in (highest last).
const (
	cardLanded cardKind = iota
	cardQuota
	cardBlocked
)

var cardWord = [...]string{"LANDED", "QUOTA", "BLOCKED"}

const (
	cardGap    = 20 * time.Second // least time between two cards
	cardHold   = 1400 * time.Millisecond
	wipeFrames = 4
	frameEvery = time.Second / bgFPS
	noticeHold = 3 // housekeeping ticks a reduced-motion notice stays
	cardRows   = 6 // rule, 3 rows of big type, info, rule
)

// titleCard is one card: its kind, how many events it stands for, and the
// latest one's detail line.
type titleCard struct {
	kind cardKind
	n    int
	info string
}

// cond is the card's colour as a condition: LANDED green, the rest red.
func (c *titleCard) cond() int {
	if c.kind == cardLanded {
		return condGreen
	}
	return condRed
}

// word is "LANDED" or "LANDED x3".
func (c *titleCard) word() string {
	if c.n > 1 {
		return fmt.Sprintf("%s x%d", cardWord[c.kind], c.n)
	}
	return cardWord[c.kind]
}

// text is the card as one line: the reduced-motion notice.
func (c *titleCard) text() string { return c.word() + " · " + c.info }

// cardState is the cards' queue and the one on screen.
type cardState struct {
	queue   []titleCard     // at most one per kind, coalesced
	cur     *titleCard      // on screen; nil = none
	frame   int             // cur's frame: 0..wipeFrames-1 wipe in, then hold
	shownAt time.Time       // when the last card or notice showed
	notice  *titleCard      // the reduced-motion notice in the header
	left    int             // housekeeping ticks the notice has left
	seen    map[string]bool // red events already carded: red shows once
}

// cardsOn is whether cards are wanted at all.
func (m *Model) cardsOn() bool { return m.style.Ghost && m.style.Cards }

// queueCard queues a card, coalesced with a queued card of its kind, and
// shows it when the gap allows. key, when set, cards an event only once.
func (m *Model) queueCard(k cardKind, info, key string) {
	cs := &m.ghost.cards
	if !m.cardsOn() {
		return
	}
	if key != "" {
		if cs.seen[key] {
			return
		}
		if cs.seen == nil {
			cs.seen = map[string]bool{}
		}
		cs.seen[key] = true
	}
	for i := range cs.queue {
		if cs.queue[i].kind == k {
			cs.queue[i].n++
			cs.queue[i].info = info
			m.nextCard()
			return
		}
	}
	cs.queue = append(cs.queue, titleCard{kind: k, n: 1, info: info})
	m.nextCard()
}

// nextCard shows the queue's most urgent card when none is on screen and
// the last showed cardGap ago: as a notice under reduced motion. The card's
// wipe rides the backdrop's tick; with the backdrop still it shows whole.
func (m *Model) nextCard() {
	cs, now := &m.ghost.cards, m.now()
	if cs.cur != nil || len(cs.queue) == 0 || !cs.shownAt.IsZero() && now.Sub(cs.shownAt) < cardGap {
		return
	}
	top := 0
	for i, c := range cs.queue {
		if c.kind > cs.queue[top].kind {
			top = i
		}
	}
	c := cs.queue[top]
	cs.queue = append(cs.queue[:top], cs.queue[top+1:]...)
	cs.shownAt = now
	if m.still {
		cs.notice, cs.left = &c, noticeHold
		return
	}
	cs.cur, cs.frame = &c, wipeFrames-1
	if m.bgRuns() {
		cs.frame = 0
	}
}

// cardAdvance sets the card on screen to the frame its age calls for and
// ends it after cardHold, or at once when its look was switched off. It
// runs on the backdrop's tick and the housekeeping tick; true when the
// card changed.
func (m *Model) cardAdvance() bool {
	cs := &m.ghost.cards
	if cs.cur == nil {
		return false
	}
	age := m.now().Sub(cs.shownAt)
	if age >= cardHold || !m.cardsOn() || m.still {
		cs.cur = nil
		return true
	}
	f := wipeFrames - 1
	if m.bgRuns() {
		f = min(int(age/frameEvery), f)
	}
	if f == cs.frame {
		return false
	}
	cs.frame = f
	return true
}

// cardTick is the housekeeping tick's share: the notice counts down, cards
// switched off drop, the card on screen ages, and a queued card shows once
// the gap has passed.
func (m *Model) cardTick() {
	cs := &m.ghost.cards
	if cs.left > 0 {
		cs.left--
		if cs.left == 0 {
			cs.notice = nil
		}
	}
	if !m.cardsOn() {
		cs.cur, cs.notice, cs.queue = nil, nil, nil
		return
	}
	m.cardAdvance()
	m.nextCard()
}

// eventCards queues the cards one poll's events call for: LANDED for a
// merge onto main, BLOCKED for a failed done-check. The start-up backlog
// cards nothing.
func (m *Model) eventCards(b eventBatch) {
	if b.first {
		return
	}
	for _, e := range b.landed {
		if e.Kind == board.KindMerge {
			m.queueCard(cardLanded, landedInfo(e), "")
		}
	}
	for _, e := range b.blocked {
		m.queueCard(cardBlocked, m.blockedInfo(e), e.Agent+"\x00"+e.Detail)
	}
}

// landedInfo is "a1b2c3d · fleet/x · x": commit, branch, agent.
func landedInfo(e board.Event) string {
	parts := []string{"fleet/" + e.Agent, e.Agent}
	if c := e.Detail; c != "" {
		parts = append([]string{c[:min(len(c), 7)]}, parts...)
	}
	return strings.Join(parts, " · ")
}

// blockedInfo is "x · go test ./... · fail (exit 1, want 0)": the agent,
// its card's check when the board has it, and the verdict.
func (m *Model) blockedInfo(e board.Event) string {
	parts := []string{e.Agent}
	for _, a := range m.agents {
		if a.Name == e.Agent && a.Card != nil && a.Card.Check != "" {
			parts = append(parts, a.Card.Check)
		}
	}
	return strings.Join(append(parts, e.Detail), " · ")
}

// cardOver lays the card on screen over the body: a band across the pane,
// centred in the body, revealed left to right while it wipes in.
func (m *Model) cardOver(blocks []string) []string {
	cs := &m.ghost.cards
	top := m.top()
	if !m.cardsOn() || m.still || cs.cur == nil || m.h-top < cardRows {
		return blocks
	}
	lines := strings.Split(strings.Join(blocks, "\n"), "\n")
	for len(lines) < m.h {
		lines = append(lines, "")
	}
	at := top + (m.h-top-cardRows)/2
	reveal := m.w * min(cs.frame+1, wipeFrames) / wipeFrames
	for i, row := range cardBand(cs.cur, m.w) {
		lines[at+i] = ansi.Truncate(row, reveal, "")
	}
	return lines
}

// cardBand is the card's rows, each w wide.
func cardBand(c *titleCard, w int) []string {
	ink := condColor(c.cond()).Bold(true)
	big := bigType(cardWord[c.kind], 2)
	if lipgloss.Width(big[0]) > w {
		big = bigType(cardWord[c.kind], 1)
	}
	centre := func(s string) string { return lipgloss.PlaceHorizontal(w, lipgloss.Center, s) }
	rows := []string{ink.Render(strings.Repeat("▄", w))}
	for _, b := range big {
		rows = append(rows, ink.Render(centre(b)))
	}
	info := c.info
	if c.n > 1 {
		info = fmt.Sprintf("x%d · %s", c.n, info)
	}
	info = ansi.Truncate(info, max(w-2, 1), "…")
	rows = append(rows, lipgloss.NewStyle().Foreground(colText).Render(centre(info)))
	return append(rows, ink.Render(strings.Repeat("▀", w)))
}

package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/theme"
)

// deckModel is the deck in the terminal: one card at a time, y/n/1-5 to
// answer, s to skip it to the back, t to type an answer, by key or click.
// An answer goes out in the background and the next card shows at once; one
// that fails comes back at the end of the deck with the reason. It opens on
// the cards it has and loads the rest (the saved pages, over the network)
// in the background, so a slow host never leaves the window blank.
type deckModel struct {
	cards    []deck.Card
	send     func(c deck.Card, pick, text string) (string, error)
	load     func() ([]deck.Card, error)
	loading  bool
	seen     map[string]bool
	w        int
	typing   bool
	text     []rune
	note     string
	answered int
	pending  int
	quitting bool
	buttons  []deckButton
	btnY     int
}

// deckButton is one clickable key on the button line: columns [x0, x1).
type deckButton struct {
	key    string
	x0, x1 int
}

// deckLoadedMsg is the whole deck, read in the background.
type deckLoadedMsg struct {
	cards []deck.Card
	err   error
}

type deckSentMsg struct {
	c    deck.Card
	pick string
	to   string
	err  error
}

// newDeckModel shows cards; load, when set, reads the whole deck after the
// first frame and adds the cards not seen yet at the end.
func newDeckModel(cards []deck.Card, load func() ([]deck.Card, error), send func(deck.Card, string, string) (string, error)) *deckModel {
	m := &deckModel{cards: cards, send: send, load: load, loading: load != nil, seen: map[string]bool{}, w: 80}
	for _, c := range cards {
		m.seen[c.ID] = true
	}
	return m
}

func (m *deckModel) Init() tea.Cmd {
	if m.load == nil {
		return nil
	}
	load := m.load
	return func() tea.Msg {
		cards, err := load()
		return deckLoadedMsg{cards, err}
	}
}

// loaded adds the cards this session has not shown, so nothing comes back
// twice: unskipped ones before the first skipped card, as deck.Order puts
// them, skipped ones at the end. The card on screen stays, so a key pressed
// as the load lands answers the card the user read.
func (m *deckModel) loaded(msg deckLoadedMsg) {
	m.loading = false
	var fresh, skipped []deck.Card
	for _, c := range msg.cards {
		if m.seen[c.ID] {
			continue
		}
		m.seen[c.ID] = true
		if c.Skipped {
			skipped = append(skipped, c)
		} else {
			fresh = append(fresh, c)
		}
	}
	at := len(m.cards)
	for i, c := range m.cards {
		if c.Skipped {
			at = i
			break
		}
	}
	if len(m.cards) > 0 {
		at = max(at, 1)
	}
	m.cards = append(slices.Insert(m.cards, at, fresh...), skipped...)
	if msg.err != nil {
		m.note = "✗ pages: " + msg.err.Error()
	}
}

func (m *deckModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w = msg.Width
	case deckLoadedMsg:
		m.loaded(msg)
	case tea.KeyPressMsg:
		if m.typing {
			return m, m.typeKey(msg)
		}
		return m, m.key(msg.String())
	case tea.MouseClickMsg:
		if m.typing {
			return m, nil
		}
		mo := msg.Mouse()
		for _, b := range m.buttons {
			if mo.Y == m.btnY && mo.X >= b.x0 && mo.X < b.x1 {
				return m, m.key(b.key)
			}
		}
	case deckSentMsg:
		m.pending--
		switch {
		case msg.err != nil && msg.pick == "skip":
			m.note = "✗ skip not saved: " + msg.err.Error()
		case msg.err != nil:
			m.cards = append(m.cards, msg.c)
			m.note = "✗ " + deckWho(msg.c) + ": " + msg.err.Error() + " (card back at the end)"
		case msg.pick != "skip":
			m.answered++
			m.note = "✓ sent to " + msg.to
		}
		if m.quitting && m.pending == 0 {
			return m, tea.Quit
		}
	}
	return m, nil
}

// key acts on one key outside typing.
func (m *deckModel) key(k string) tea.Cmd {
	switch k {
	case "q", "esc", "ctrl+c":
		if m.pending == 0 {
			return tea.Quit
		}
		m.quitting, m.note = true, "sending…"
		return nil
	}
	if len(m.cards) == 0 {
		return nil
	}
	c := m.cards[0]
	switch k {
	case "s", "space":
		c.Skipped = true
		m.cards = append(m.cards[1:], c)
		return m.dispatch(c, "skip", "")
	case "t":
		m.typing, m.text = true, nil
		return nil
	}
	pick, err := deck.Pick(c, k)
	if err != nil {
		if len(k) == 1 {
			m.note = deckHint(c)
		}
		return nil
	}
	m.cards = m.cards[1:]
	return m.dispatch(c, pick, "")
}

func (m *deckModel) typeKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.typing = false
		return nil
	case "enter":
		m.typing = false
		text := strings.TrimSpace(string(m.text))
		if text == "" || len(m.cards) == 0 {
			return nil
		}
		c := m.cards[0]
		m.cards = m.cards[1:]
		return m.dispatch(c, "", text)
	case "backspace":
		if len(m.text) > 0 {
			m.text = m.text[:len(m.text)-1]
		}
		return nil
	}
	if t := msg.Key().Text; t != "" {
		m.text = append(m.text, []rune(t)...)
	}
	return nil
}

// dispatch sends the answer (or the skip) in the background.
func (m *deckModel) dispatch(c deck.Card, pick, text string) tea.Cmd {
	m.pending++
	m.note = ""
	send := m.send
	return func() tea.Msg {
		to, err := send(c, pick, text)
		return deckSentMsg{c: c, pick: pick, to: to, err: err}
	}
}

func deckHint(c deck.Card) string {
	if c.Kind == deck.Page && c.Recommend == "" {
		return fmt.Sprintf("no recommendation: press 1-%d, t to type, or s to skip", len(c.Options))
	}
	return "y yes · n no · s skip · t type · q quit"
}

func (m *deckModel) View() tea.View { return screenView(m.draw(), true) }

var (
	deckDim  = lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Muted))
	deckHead = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(theme.Waiting))
	deckKey  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(theme.Select))
)

func (m *deckModel) draw() string {
	w := max(m.w-4, 20)
	body := lipgloss.NewStyle().Width(w)
	var lines []string
	add := func(s ...string) { lines = append(lines, s...) }
	head := fmt.Sprintf("fleet deck · %d open · %d answered", len(m.cards), m.answered)
	if m.loading {
		head += " · loading pages…"
	}
	add(deckHead.Render(head), "")
	switch {
	case len(m.cards) == 0 && m.loading:
		add("Loading the deck…")
	case len(m.cards) == 0:
		add("Nothing waits on you. q quits.")
	default:
		c := m.cards[0]
		meta := deckWho(c) + " · " + c.Kind + " · " + board.Age(time.Since(c.Since)) + " ago"
		if c.Skipped {
			meta += " · skipped before"
		}
		add(deckDim.Render(meta), "", body.Render(oneLine(c.Ask)))
		if c.Context != "" {
			add("", deckDim.Render(body.Render(oneLine(c.Context))))
		}
		if len(c.Options) > 0 {
			add("")
			for i, o := range c.Options {
				rec := ""
				if o.ID == c.Recommend {
					rec = deckDim.Render("  ← recommended (y)")
				}
				add(fmt.Sprintf("  %s %s%s", deckKey.Render(fmt.Sprint(i+1)), o.Label, rec))
			}
		}
	}
	add("")
	m.buttons = m.buttons[:0]
	if m.typing {
		add("answer: "+string(m.text)+"▏", deckDim.Render("enter sends · esc cancels"))
	} else if len(m.cards) > 0 {
		m.btnY = strings.Count(strings.Join(lines, "\n"), "\n") + 1
		add(m.buttonLine())
	}
	if m.note != "" {
		add("", m.note)
	}
	for i, l := range lines {
		lines[i] = "  " + l
	}
	return strings.Join(lines, "\n")
}

// buttonLine draws the keys and records where each is, for clicks.
func (m *deckModel) buttonLine() string {
	m.buttons = m.buttons[:0]
	x := 2 // the left margin draw adds
	var b strings.Builder
	for _, k := range [][2]string{{"y", "yes"}, {"n", "no"}, {"s", "skip"}, {"t", "type"}, {"q", "quit"}} {
		seg := "[" + k[0] + "] " + k[1]
		m.buttons = append(m.buttons, deckButton{key: k[0], x0: x, x1: x + len(seg)})
		b.WriteString(deckKey.Render("["+k[0]+"]") + " " + k[1] + "   ")
		x += len(seg) + 3
	}
	return b.String()
}

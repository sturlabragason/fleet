package ui

import (
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/logx"
)

// View is the overview's frame: the alternate screen with cell mouse
// reports, drawn by render.
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// render draws the header and a card per agent wrapped to the pane. When the
// cards don't all fit it switches to tiers (tiers.go); a pane too short for
// a card row gets one line of chips instead.
func (m *Model) render() (out string) {
	defer func() {
		if r := recover(); r != nil {
			logx.For("ui").Error("panic in View", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			out = fmt.Sprintf("render error: %v (see log)", r)
		}
	}()
	if m.w == 0 {
		return "loading…"
	}
	top := []string{m.header()}
	if m.radarShown() {
		top = append(top, m.radarLine())
	}
	return m.frame(func() string { return zone.Scan(m.fitPane(m.cardOver(append(top, m.ghostScreen()...)))) })
}

// body is everything below the header: the help overlay, the tiers, or the
// card grid and its overflow line.
func (m *Model) body() []string {
	switch {
	case m.ans != nil:
		return m.answerLines()
	case m.wv != nil:
		return m.waitsLines()
	}
	if v := extView(m); v != nil {
		return v.Lines(m)
	}
	if m.help != nil {
		return strings.Split(m.helpOverlay(), "\n")
	}
	if m.tp != nil { // the tiles stay below the picker: they are the preview
		return append(m.themeLines(), m.tiles()...)
	}
	return m.tiles()
}

// tiles is the splash, the tiers, or the card grid and its overflow line.
func (m *Model) tiles() []string {
	m.bars = board.Bars(m.agents)
	if len(m.agents) == 0 {
		if m.bgOnEmpty() { // the moving mark fills the pane instead (ADR-176)
			return nil
		}
		return m.splash()
	}
	if tv, ok := m.tiers(); ok { // past one screen of cards (ADR-32)
		return m.tierLines(tv)
	}
	g := m.grid()
	var lines []string
	for i := 0; i < g.Cards; i += g.Cols {
		var row []string
		for j := i; j < min(i+g.Cols, g.Cards); j++ {
			row = append(row, m.tileSized(m.agents[j], g.TileW, g.TileH))
		}
		lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, row...))
	}
	if c := m.chips(m.agents[g.Cards:], g.Cards == 0); c != "" {
		lines = append(lines, c)
	}
	return lines
}

// fitPane fits the lines to the pane (ADR-54): every line is cut to the pane
// width so nothing can wrap, and the frame is padded with blank lines to the
// full pane height so every row is rewritten. Without the padding a frame
// that needs fewer rows than the last one leaves the old rows on screen --
// after four agents close, their tiles and reports stay behind.
func (m *Model) fitPane(blocks []string) string {
	lines := strings.Split(strings.Join(blocks, "\n"), "\n")
	for i, l := range lines {
		if ansi.StringWidth(l) > m.w {
			lines[i] = ansi.Truncate(l, m.w, "")
		}
	}
	for len(lines) < m.h { // bubbletea drops lines past the pane from the top
		lines = append(lines, "")
	}
	// The frame is exactly m.h lines: no trailing newline (a full pane would
	// push the header off the top) and no overflow (bubbletea would drop the
	// top lines, header first). An over-tall frame loses its bottom rows --
	// the "+N hidden" or "↓ more" line -- so body() must keep inside bodyH.
	return strings.Join(lines[:max(min(len(lines), m.h), 1)], "\n")
}

// helpOverlay is the key list centred below the header, from the shared
// viewer (keys.Viewer): two columns when the pane is wide, scrolling (↑↓,
// PgUp/PgDn, wheel) when it is still too tall, / to filter.
func (m *Model) helpOverlay() string {
	avail := max(m.bodyH(), 1)
	lines := m.help.Render(m.w, avail, keys.Themed())
	bw := 0
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.w, "")
		bw = max(bw, ansi.StringWidth(lines[i]))
	}
	for i, l := range lines { // one block width, so Place centres the block, not each line
		lines[i] = l + strings.Repeat(" ", bw-ansi.StringWidth(l))
	}
	return lipgloss.Place(m.w, avail, lipgloss.Center, lipgloss.Center, strings.Join(lines, "\n"))
}

func (m *Model) header() string {
	counts := map[string]int{}
	for _, a := range m.agents {
		counts[a.Shown()]++
	}
	k := -1
	if !m.still {
		k = m.tick
	}
	name := " " + logo.Glint(k)
	h := fmt.Sprintf(" · %d agents · %d working · %d waiting · %d error", len(m.agents), counts["working"], counts["waiting"], counts["error"]+counts["stuck"])
	idle := lipgloss.NewStyle().Foreground(colIdle)
	badge := reportBadge(m.reports)
	if by := strings.TrimSpace(m.badgeBy); by != "" && m.reports > 0 {
		badge = "  " + by
	}
	badge += waitBadge(m.agents, m.now())
	badge += extBadge(m)
	if !m.offline.IsZero() { // steady text, no age ticking (ADR-110)
		badge = "  " + offlineMark + " offline since " + m.offline.Format("15:04") + badge
	}
	landed := m.landedBadge()
	if m.style.Ghost { // the condition header replaces the logo and counts (ADR-342)
		name, h, landed = m.ghostLead(), "", m.ghostLanded()
	}
	room := m.w - ansi.StringWidth(name) - ansi.StringWidth(h) - ansi.StringWidth(badge) - ansi.StringWidth(landed) - 2
	var hint string
	switch {
	case m.msg != "":
		hint = idle.Render("  " + m.msg)
	case m.target != "":
		// DESIGN.md §5e: name the target and the next action.
		mark := targetMark + " " + m.target
		line := keys.HintWith([]string{mark, "click card replace"}, keys.ScopeTarget, room)
		hint = "  " + targetStyle.Render(mark) + idle.Render(strings.TrimPrefix(line, mark))
	case m.be.WallEnabled():
		hint = idle.Render("  " + keys.HintWith([]string{"no " + targetMark + " pane", "click a wall pane to pick one"}, keys.ScopeNoTarget, room))
	default:
		hint = idle.Render("  " + keys.Hint(keys.ScopeOverview, room))
	}
	rest := lipgloss.NewStyle().Bold(true).Render(h) + badgeStyle.Render(badge) + landed + hint
	return ansi.Truncate(name+rest, m.w, "…")
}

// reportBadge is the unread-report count for the header (ADR-36), "" when
// nothing is unread; it clears as soon as the admiral reads the reports.
func reportBadge(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "  " + reportMark + " 1 report"
	}
	return fmt.Sprintf("  %s %d reports", reportMark, n)
}

// waitBadge is "N waiting on you (oldest 6h)": the agents whose ask is
// open (board.Agent.OpenAsk), "" when none. Fleet's own notices are not
// counted. Plain text, no blink (ADR-81, ADR-130).
func waitBadge(agents []*board.Agent, now time.Time) string {
	n, oldest := 0, now
	for _, a := range agents {
		if a.OpenAsk() {
			n++
			if a.Report.At.Before(oldest) {
				oldest = a.Report.At
			}
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("  %d waiting on you (oldest %s)", n, board.Age(now.Sub(oldest)))
}

// offlineMark opens the header's network-down note (ADR-110).
const offlineMark = "⊘"

// reportMark opens the unread-report badge: one static dot, the same glyph
// the tmux status line and the admiral border use (ADR-81).
const reportMark = "●"

// badgeStyle draws the unread-report badge: the waiting colour, the role the
// status-line badge already wears for the same state. No new role.
var badgeStyle = lipgloss.NewStyle().Foreground(colWaitA)

// line3 is the tile's last line: the latest report while the agent is not
// working (DESIGN §6.7), else the last screen line.
func line3(a *board.Agent, w int) string {
	if r := a.Report; r != nil && a.Status != "working" {
		g, c := reportStyle(r.State)
		st := r.State
		if a.Answered() {
			st += " (answered)"
		}
		return lipgloss.NewStyle().Foreground(c).Render(ansi.Truncate(g+" "+st+": "+r.Summary, w, "…"))
	}
	return lipgloss.NewStyle().Foreground(colText).Render(shorten(a.LastLine, w))
}

// cardMark opens the task-card line on a tile (DESIGN §18 #5, ADR-43).
const cardMark = "◇"

// cardLine is the tile's task-card line: the done-check verdict once fleet
// has run it, else the card's goal. "" when the agent has no card or there
// is no room. It wears roles the tile already has: idle for the goal, the
// report colours for the verdict.
func cardLine(a *board.Agent, w int) string {
	c := a.Card
	if c == nil || w < 4 {
		return ""
	}
	if ch := c.Checked; ch != nil {
		g, col := reportStyle("done")
		if !ch.Pass {
			g, col = reportStyle("blocked")
		}
		return lipgloss.NewStyle().Foreground(col).Render(ansi.Truncate(g+" done-check "+ch.Verdict(), w, "…"))
	}
	text := c.Goal
	if text == "" {
		text = c.Check
	}
	if text == "" {
		return ""
	}
	return lipgloss.NewStyle().Foreground(colIdle).Render(ansi.Truncate(cardMark+" "+text, w, "…"))
}

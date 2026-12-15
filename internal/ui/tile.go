package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/layout"
	"github.com/sturlabragason/fleet/internal/theme"
)

// barOf is the agent's progress bar (ADR-237), with its squad roll-up when
// tiles() has computed the bars of this frame.
func (m *Model) barOf(a *board.Agent) board.Bar {
	if b, ok := m.bars[a.Name]; ok {
		return b
	}
	return a.BarAt()
}

// barCell draws a progress bar on a tile in its status colour (ADR-237).
// "" when unknown or under BarCells+4 cells.
func barCell(b board.Bar, col color.Color, w int) string {
	if !b.Known || w < board.BarCells+4 {
		return ""
	}
	return lipgloss.NewStyle().Foreground(col).Render(ansi.Truncate(b.String(), w, ""))
}

// tileRow4 is the tile's fourth line: the progress bar, then the subagent
// dots and the task-card line, dots at most half of what the bar leaves
// when a card wants the rest. "" when the agent has none of them.
func tileRow4(a *board.Agent, bar string, w int) string {
	if bar != "" {
		w -= ansi.StringWidth(bar) + 2
		if w < 4 {
			return bar
		}
		if rest := tileRow4(a, "", w); rest != "" {
			return bar + "  " + rest
		}
		return bar
	}
	dotW := w
	if a.Card != nil {
		dotW = w / 2
	}
	dots := subagentRow(a.Subagents, dotW)
	rest := w
	if dots != "" {
		rest -= ansi.StringWidth(dots) + 2
	}
	cl := cardLine(a, rest)
	switch {
	case dots == "":
		return cl
	case cl == "":
		return dots
	}
	return dots + "  " + cl
}

// grid is the card layout for the current pane and agent count.
func (m *Model) grid() layout.TileGrid {
	return m.cfg.Tiles(m.w, m.bodyH(), len(m.agents))
}

// tile is a small card, tw wide.
func (m *Model) tile(a *board.Agent, tw int) string { return m.tileSized(a, tw, m.cfg.TileH) }

// tileSized is a card tw wide and th tall; from richRows body rows it is a
// medium or large card (ADR-238).
func (m *Model) tileSized(a *board.Agent, tw, th int) string {
	shown := a.Shown() // waiting for an agent idle on its question (ADR-90)
	col := statusColor(shown)
	w := tw - 2
	border := lipgloss.RoundedBorder()
	if a.Name == m.sel {
		border = lipgloss.ThickBorder()
	}
	bc := col
	if a.Name == m.sel {
		bc = cursorColor(col)
	}
	if m.flashing(a.Name) { // landed (ADR-247): double wins over the cursor's thick border
		border, bc = lipgloss.DoubleBorder(), colWorking
	}
	wall := ""
	if m.onWall[a.Name] {
		wall = " ▣"
	}
	tgt, tw2 := "", 0 // the ⚑ and ▶ after the name of a pinned / ▶ agent
	if m.pinned[a.Name] {
		tgt, tw2 = pinStyle.Render(" "+pinMark), 2
	}
	if a.Name == m.target {
		tgt, tw2 = tgt+targetStyle.Render(" "+targetMark), tw2+2
	}
	if a.Leader {
		tgt, tw2 = tgt+leadStyle.Render(" "+leadMark), tw2+2
	}
	if a.WithUser(m.now()) {
		tgt, tw2 = tgt+leadStyle.Render(" "+userMark), tw2+2
	}
	noReport := a.NoReportTag(m.now())
	if noReport != "" {
		tgt, tw2 = tgt+noReportStyleOf(noReport).Render(" "+noReportMark), tw2+2
	}
	// The badge takes what the name (up to 8 cells), a team ◆ and the marks
	// leave on line 1 (inner is w-4).
	if wc := whereChip(a, w-13-tw2-min(ansi.StringWidth(a.Name), 8)); wc != "" {
		tgt, tw2 = tgt+" "+wc, tw2+1+ansi.StringWidth(wc)
	}
	chip := m.ownerChip(a)
	plate := m.idPlate(a, col) // ghost only (ADR-342)
	tw2 += ansi.StringWidth(chip) + ansi.StringWidth(plate)
	inner := w - 4
	st1 := cursorStyle(lipgloss.NewStyle().Foreground(col).Bold(true), a.Name == m.sel)
	if a.Name == m.sel {
		st1 = st1.Foreground(cursorColor(col))
	}
	l1 := st1.Render(theme.Glyph(shown)+" "+ansi.Truncate(a.Name, inner-4-tw2, "…")) + tgt + st1.Render(wall)
	st := shown
	if a.Asking() {
		st += " · question"
	}
	if a.Plan != "" {
		st += " · plan " + a.Plan
	}
	if m.ciWait[a.Name] {
		st += " · ci-wait"
	}
	if noReport != "" {
		st += " · no report"
	}
	state := strings.TrimSpace(st + m.queueMark(a.Name) + " " + since(a.StatusSince, m.now()))
	meta := metaLineMark(a.Profile, driverMark(a), state, inner)
	l2 := lipgloss.NewStyle().Foreground(colIdle).Render(meta)
	if ti, ok := m.teams[a.Name]; ok && ti.Team != "" {
		ts := lipgloss.NewStyle().Foreground(lipgloss.Color(ti.Color))
		l1 = st1.Render(theme.Glyph(shown)+" "+ansi.Truncate(a.Name, inner-4-2-tw2, "…")) + tgt + " " + ts.Render(teamMark)
		if wall != "" {
			l1 += st1.Render(wall)
		}
		if tn := teamLabel(ti.Team, inner-ansi.StringWidth(meta)-3); tn != "" {
			l2 = ts.Render(tn) + lipgloss.NewStyle().Foreground(colIdle).Render(" · "+meta)
		}
	}
	if m.style.Ghost {
		l2 = m.ghostMeta(a, shown, state, inner, col)
	}
	l1 = chip + plate + l1
	if m.flashing(a.Name) {
		l2 = lipgloss.NewStyle().Foreground(colWorking).Bold(true).Render("✔ landed")
	}
	text := l1 + "\n" + l2 + "\n"
	switch n := th - 4; {
	case m.style.Ghost:
		text += m.ghostBody(a, inner, n, col)
	case n >= richRows:
		text += strings.Join(m.richLines(a, inner, n, col), "\n")
	default:
		text += m.smallLines(a, inner, col)
	}
	body := lipgloss.NewStyle().Width(inner+2).Padding(0, 1).Render(text)
	t := lipgloss.NewStyle().Border(border).BorderForeground(bc).Width(tw).Height(th).Render(body) // v2 sizes include the border
	return zone.Mark("tile-"+a.Name, t)
}

// smallLines are a small card's last two rows: the report or the screen
// line, then the bar, subagent dots and task card.
func (m *Model) smallLines(a *board.Agent, inner int, col color.Color) string {
	l3 := line3(a, inner)
	if a.Status == "queued" { // no pane yet: the start of the goal
		l3 = lipgloss.NewStyle().Foreground(colIdle).Render(shorten(a.Goal, inner))
	}
	if l4 := tileRow4(a, barCell(m.barOf(a), col, inner), inner); l4 != "" {
		return l3 + "\n" + l4
	}
	return l3
}

// chips is the overflow line: how many agents have no card, then a chip for
// each that fits and "+k" for the rest. all is true when no card fits at
// all; the line then holds every agent and only counts what it cuts.
func (m *Model) chips(rest []*board.Agent, all bool) string {
	if len(rest) == 0 {
		return ""
	}
	dim := lipgloss.NewStyle().Foreground(colIdle)
	line := " "
	if !all {
		line += dim.Render(fmt.Sprintf("+%d hidden:", len(rest))) + "  "
	}
	for i, a := range rest {
		cur := a.Name == m.sel
		sc := statusColor(a.Shown())
		if cur {
			sc = cursorColor(sc)
		}
		st := cursorStyle(lipgloss.NewStyle().Foreground(sc), cur)
		c := m.ownerChip(a) + st.Render(theme.Glyph(a.Shown())+" "+a.Name+m.queueMark(a.Name))
		if m.pinned[a.Name] {
			c += pinStyle.Render(" " + pinMark)
		}
		if a.Name == m.target {
			c += targetStyle.Render(" " + targetMark)
		}
		if a.Leader {
			c += leadStyle.Render(" " + leadMark)
		}
		if a.WithUser(m.now()) {
			c += leadStyle.Render(" " + userMark)
		}
		if ti, ok := m.teams[a.Name]; ok && ti.Team != "" {
			c += " " + lipgloss.NewStyle().Foreground(lipgloss.Color(ti.Color)).Render(teamMark)
		}
		more := ""
		if left := len(rest) - i - 1; left > 0 {
			more = fmt.Sprintf("  +%d", left)
		}
		if ansi.StringWidth(line+c+more) > m.w {
			return ansi.Truncate(line+dim.Render(fmt.Sprintf("+%d", len(rest)-i)), m.w, "")
		}
		line += zone.Mark("tile-"+a.Name, c) + "  "
	}
	return strings.TrimRight(line, " ")
}

// queueMark is " #n" for a queued agent (1 = starts next), else "".
func (m *Model) queueMark(name string) string {
	if n := m.queuePos[name]; n > 0 {
		return fmt.Sprintf(" #%d", n)
	}
	return ""
}

// whereChip is the badge of an agent that runs off this machine (ADR-150),
// "☁ homelab" reversed on Subtext0 like its pane border, or the bare ☁ when
// that is wider than w cells (at most 12); "" for a local one.
func whereChip(a *board.Agent, w int) string {
	b := board.WhereBadge(a.Where)
	if b == "" {
		return ""
	}
	if ansi.StringWidth(b) > min(w, 12) {
		b = "☁"
	}
	st := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Crust)).Background(lipgloss.Color(theme.Subtext0)).Bold(true)
	return st.Render(" " + b + " ")
}

// driverMark follows the profile on the tile's second line: "·acp" for an
// agent on the acp driver (ADR-77), "" for tmux.
func driverMark(a *board.Agent) string {
	if a.ACP() {
		return "·" + board.DriverACP
	}
	return ""
}

// metaLineMark is metaLine with mark kept right after the profile; the
// profile is cut before the mark.
func metaLineMark(profile, mark, state string, w int) string {
	if mark == "" {
		return metaLine(profile, state, w)
	}
	full := profile + mark + " · " + state
	if ansi.StringWidth(full) <= w {
		return full
	}
	if room := w - ansi.StringWidth(mark+" · "+state); room >= 4 {
		return ansi.Truncate(profile, room, "…") + mark + " · " + state
	}
	return metaLine(profile+mark, state, w)
}

// teamLabel is the team name in front of a team tile's meta line, cut to
// room cells (at most 10), or "" when under 4 fit: the profile and state
// come first, and the ◆ on line 1 still marks the team (ADR-296).
func teamLabel(team string, room int) string {
	if room < 4 {
		return ""
	}
	return ansi.Truncate(team, min(room, 10), "…")
}

// metaLine is "profile · state" in w cells. The state (status and age) is
// kept whole; the profile is cut first.
func metaLine(profile, state string, w int) string {
	full := profile + " · " + state
	if ansi.StringWidth(full) <= w {
		return full
	}
	if room := w - ansi.StringWidth(" · "+state); room >= 4 {
		return ansi.Truncate(profile, room, "…") + " · " + state
	}
	return ansi.Truncate(state, w, "…")
}

// shorten fits a pane's last line into w cells: runs of spaces collapse,
// then brackets go ("53% (105k/200k)" -> "53% 105k/200k"), then it is cut.
func shorten(s string, w int) string {
	s = strings.Join(strings.Fields(s), " ")
	if ansi.StringWidth(s) > w {
		s = strings.Join(strings.Fields(strings.NewReplacer("(", " ", ")", " ", "[", " ", "]", " ").Replace(s)), " ")
	}
	return ansi.Truncate(s, w, "…")
}

// teamMark follows the name of an agent in a team (● is the waiting glyph).
const teamMark = "◆"

// targetMark follows the name of the agent in the ▶ target slot (DESIGN.md §5e).
const targetMark = "▶"

// pinMark follows the name of a pinned agent (DESIGN.md §5e), before ▶ and
// the team mark; one cell wide.
const pinMark = "⚑"

// leadMark follows the name of a squad leader (ADR-53), after ⚑ and ▶ and
// before the team ◆; one cell wide. Its members need no mark of their own:
// a squad is a team, so they already carry ◆ in the squad colour.
const leadMark = "▲"

// userMark follows the name of an agent the user talks to directly: flagged
// interactive, or typed in lately (ADR-61); after ▲, before ◆; one cell.
const userMark = "✎"

// noReportMark follows the name of an agent that went idle mid-task without
// a report (ADR-68), in the waiting colour: it needs a nudge, not a fold.
const noReportMark = "…"

// noReportStyleOf is the … colour for a NoReportTag: waiting for an agent
// that needs a nudge, muted for the user's own agent (ADR-68).
func noReportStyleOf(tag string) lipgloss.Style {
	if tag == "user" {
		return leadStyle
	}
	return noReportStyle
}

func since(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t).Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

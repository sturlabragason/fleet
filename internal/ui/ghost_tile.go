package ui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/theme"
)

// ContextBackend reports how full each agent's context window is, in
// percent, from its spend (spend.Context); an agent without a figure is
// missing. The poll asks only while the ghost style is on (ADR-342).
type ContextBackend interface {
	Context() map[string]int
}

// ctxWarn is the context fill at which the ghost gauge turns amber: the
// point where an agent needs a handover (ADR-342, spend.RefillPct).
const ctxWarn = 80

// gaugeCells is how many ▰ the CTX gauge has.
const gaugeCells = 5

// idPlate is the ghost tile's id plate: the agent's number reversed on its
// status colour, so the user can say "dive 07" (ADR-342). "" in classic or
// before the first poll numbered the agent.
func (m *Model) idPlate(a *board.Agent, col color.Color) string {
	n := m.plates[a.Name]
	if !m.style.Ghost || n == 0 {
		return ""
	}
	st := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Crust)).Background(col).Bold(true)
	return st.Render(fmt.Sprintf("%02d", n)) + " "
}

// ghostMeta is the ghost tile's second line: the state's first word (the
// status, or the word that stands in for it) in capitals with its marks
// and age, then the model and the squad, each dropped when it does not fit
// in w cells.
func (m *Model) ghostMeta(a *board.Agent, state string, w int, col color.Color) string {
	word, rest, _ := strings.Cut(state, " ")
	head := ansi.Truncate(strings.TrimSpace(strings.ToUpper(word)+" "+rest), w, "…")
	used := ansi.StringWidth(head)
	var more strings.Builder
	for _, p := range append([]string{shortModel(a.Model)}, m.crew(a)...) {
		if p == "" || used+3+ansi.StringWidth(p) > w {
			continue
		}
		more.WriteString(" · " + p)
		used += 3 + ansi.StringWidth(p)
	}
	return lipgloss.NewStyle().Foreground(col).Bold(true).Render(head) +
		lipgloss.NewStyle().Foreground(colIdle).Render(more.String())
}

// ghostGauge is the CTX gauge and the output sparkline in w cells:
// "CTX ▰▰▰▱▱ 62% ⣀⣤⣿⣶…". The label goes first when space is short, then
// the oldest minutes of the trace. The gauge turns amber at ctxWarn.
func (m *Model) ghostGauge(a *board.Agent, w int, col color.Color) string {
	pct, ok := m.ctxPct[a.Name]
	gc, num := colIdle, "--"
	fill := 0
	if ok {
		pct = min(max(pct, 0), 100)
		gc, num = col, fmt.Sprintf("%d%%", pct)
		fill = (pct*gaugeCells + 50) / 100
		if pct >= ctxWarn {
			gc = colWaitA
		}
	}
	gauge := strings.Repeat("▰", fill) + strings.Repeat("▱", gaugeCells-fill) + fmt.Sprintf("%5s", num)
	gw := ansi.StringWidth(gauge)
	if gw > w {
		return ""
	}
	dim := lipgloss.NewStyle().Foreground(colIdle)
	out := lipgloss.NewStyle().Foreground(gc).Render(gauge)
	room := w - gw - 1
	if room-4 >= traceMins {
		out, room = dim.Render("CTX ")+out, room-4
	}
	if sp := m.traces[a.Name].spark(m.now(), room); sp != "" {
		out += " " + lipgloss.NewStyle().Foreground(col).Render(sp)
	}
	return out
}

// ghostBody is the ghost tile's rows below its first two, n of them in w
// cells: the gauge and trace, then on a small tile the last output line
// (after the progress bar when there is one) and the classic fourth row
// when room is left; a medium or large tile keeps its classic rows below
// the gauge.
func (m *Model) ghostBody(a *board.Agent, w, n int, col color.Color) string {
	rows := []string{m.ghostGauge(a, w, col)}
	if n >= richRows {
		return strings.Join(append(rows, m.richLines(a, w, n-1, col)...), "\n")
	}
	bar := barCell(m.barOf(a), col, w)
	last := nowText(a, w)
	if a.Status == "queued" {
		last = lipgloss.NewStyle().Foreground(colIdle).Render(shorten(goalOf(a), w))
	} else if last != "" {
		last = lipgloss.NewStyle().Foreground(colText).Render(last)
	}
	if n >= 3 {
		rows = append(rows, last, tileRow4(a, bar, w))
	} else if rest := w - ansi.StringWidth(bar) - 2; bar != "" && rest >= 8 {
		rows = append(rows, bar+"  "+ansi.Truncate(last, rest, "…"))
	} else {
		rows = append(rows, last)
	}
	return strings.TrimRight(strings.Join(rows[:min(len(rows), n)], "\n"), "\n")
}

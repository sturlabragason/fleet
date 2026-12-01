package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/layout"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/theme"
)

// Workstream radar (ADR-249): one strip under the header, a cell per area
// (the repo an agent works in), its heat (how recently anything happened
// there) and the number of agents in it waiting on you. v hides it.

// Heat levels of a radar cell.
const (
	heatCold = iota // nothing for an hour
	heatCool        // something in the last hour
	heatWarm        // something in the last 15 minutes
	heatHot         // an agent is working now
)

var heatGlyph = [...]string{"·", "░", "▒", "▓"}

// radarNameMax is the widest an area name is drawn.
const radarNameMax = 12

// radarGap is the blank between two cells.
const radarGap = 2

type radarCell struct {
	area  string
	heat  int
	waits int
}

// radarCells groups the agents by area: waits first (most first), then
// hotter, then by name.
func radarCells(agents []*board.Agent, touched map[string]time.Time, now time.Time) []radarCell {
	by := map[string]*radarCell{}
	var out []*radarCell
	for _, a := range agents {
		area := recall.Area(a.Dir)
		c := by[area]
		if c == nil {
			c = &radarCell{area: area}
			by[area] = c
			out = append(out, c)
		}
		if a.OpenAsk() {
			c.waits++
		}
		c.heat = max(c.heat, agentHeat(a, touched[a.Name], now))
	}
	cells := make([]radarCell, len(out))
	for i, c := range out {
		cells[i] = *c
	}
	slices.SortFunc(cells, func(a, b radarCell) int {
		return cmp.Or(cmp.Compare(b.waits, a.waits), cmp.Compare(b.heat, a.heat), strings.Compare(a.area, b.area))
	})
	return cells
}

// agentHeat is one agent's heat: hot while it works, else by its newest
// screen change, status change or event.
func agentHeat(a *board.Agent, event, now time.Time) int {
	if a.Shown() == "working" {
		return heatHot
	}
	last := slices.MaxFunc([]time.Time{a.LastChange, a.StatusSince, event}, time.Time.Compare)
	switch age := now.Sub(last); {
	case age < 15*time.Minute:
		return heatWarm
	case age < time.Hour:
		return heatCool
	}
	return heatCold
}

// radarShown is whether the strip is drawn: on (v), over the tiles, and
// with at least two areas -- one would only repeat the header.
func (m *Model) radarShown() bool {
	if m.radarOff || m.ans != nil || m.wv != nil || m.help != nil || extViewOpen(m) {
		return false
	}
	areas := map[string]bool{}
	for _, a := range m.agents {
		if areas[recall.Area(a.Dir)] = true; len(areas) >= 2 {
			return true
		}
	}
	return false
}

// top is how many rows sit above the body.
func (m *Model) top() int { return layout.Top(m.radarShown()) }

// bodyH is the height left for the body under the header and strip.
func (m *Model) bodyH() int { return m.h - m.top() }

// radarLine is the strip: as many cells as fit, then "+N".
func (m *Model) radarLine() string {
	cells := radarCells(m.agents, m.juice.touched, m.now())
	drawn := make([]string, len(cells))
	widths := make([]int, len(cells))
	for i, c := range cells {
		drawn[i] = radarCellText(c)
		widths[i] = ansi.StringWidth(drawn[i])
	}
	more := func(cut int) string { return "+" + strconv.Itoa(cut) }
	n := layout.Strip(m.w-1, radarGap, widths, func(cut int) int { return len(more(cut)) })
	gap := strings.Repeat(" ", radarGap)
	line := " " + strings.Join(drawn[:n], gap)
	if n < len(cells) {
		if n > 0 {
			line += gap
		}
		line += lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Muted)).Render(more(len(cells) - n))
	}
	return line
}

// radarCellText is "name ▓ 2": the name grey (bright when something waits),
// the heat on the grey ramp, the waits in the waiting colour.
func radarCellText(c radarCell) string {
	name := lipgloss.NewStyle().Foreground(colIdle)
	if c.waits > 0 {
		name = name.Foreground(colText)
	}
	heat := lipgloss.NewStyle()
	switch c.heat {
	case heatCold:
		heat = heat.Foreground(colGone)
	case heatCool:
		heat = heat.Foreground(colIdle)
	case heatWarm:
		heat = heat.Foreground(colText)
	default:
		heat = heat.Foreground(colText).Bold(true)
	}
	s := name.Render(ansi.Truncate(c.area, radarNameMax, "…")) + " " + heat.Render(heatGlyph[c.heat])
	if c.waits > 0 {
		s += " " + lipgloss.NewStyle().Foreground(colWaitA).Bold(true).Render(strconv.Itoa(c.waits))
	}
	return s
}

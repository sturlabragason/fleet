package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/theme"
)

// Colours per status, all steady: nothing on the overview blinks or
// animates (ADR-81). They are rebuilt
// whenever the active palette changes, because a lipgloss colour is a value,
// not a reference (ADR-55).
var (
	colWorking color.Color
	colWaitA   color.Color
	colError   color.Color
	colIdle    color.Color
	colGone    color.Color
	colSelect  color.Color
	colText    color.Color

	leadStyle     lipgloss.Style // leadMark: Overlay1, like ⚑, so no new colour role
	pinStyle      lipgloss.Style // pinMark: Overlay1, never the select colour
	targetStyle   lipgloss.Style // targetMark: always the select colour, bold
	noReportStyle lipgloss.Style // noReportMark: the waiting colour
)

func init() { theme.OnChange(applyTheme) }

func applyTheme() {
	colWorking = lipgloss.Color(theme.Working)
	colWaitA = lipgloss.Color(theme.Waiting)
	colError = lipgloss.Color(theme.Error)
	colIdle = lipgloss.Color(theme.Idle)
	colGone = lipgloss.Color(theme.Gone)
	colSelect = lipgloss.Color(theme.Select)
	colText = lipgloss.Color(theme.Text)

	dim := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Overlay1))
	leadStyle, pinStyle = dim, dim
	targetStyle = lipgloss.NewStyle().Foreground(colSelect).Bold(true)
	noReportStyle = lipgloss.NewStyle().Foreground(colWaitA)
}

// statusColor is an agent status's colour from the one state table
// (theme/states.go, ADR-201).
func statusColor(st string) color.Color { return lipgloss.Color(theme.Status(st)) }

// reportStyle is the glyph and colour of a report state on a tile.
func reportStyle(state string) (string, color.Color) {
	g, hex := theme.Report(state)
	return g, lipgloss.Color(hex)
}

// answeredMark opens an answered question or blocked report on a tile.
const answeredMark = "↺"

// reportHead is the glyph, label and colour of the agent's latest report.
// An answered ask is dimmed under answeredMark, not drawn red or amber: the
// agent has moved past it. Callers check a.Report is set.
func reportHead(a *board.Agent) (glyph, label string, c color.Color) {
	if a.Answered() {
		return answeredMark, a.ReportLabel(), colIdle
	}
	g, c := reportStyle(a.Report.State)
	return g, a.ReportLabel(), c
}

// cursorStyle marks the overview cursor (ADR-37): an underline, in whatever
// colour the cell already carries, which for an agent is its status colour.
// Lavender (colSelect) is left to the ▶ target mark alone, so the two states
// never look alike.
func cursorStyle(s lipgloss.Style, on bool) lipgloss.Style {
	if !on {
		return s
	}
	return s.Underline(true)
}

// cursorColor is the ink of a cursor cell: the status colour, except for the
// statuses that are meant to recede. Surface2 (gone, queued) is 2.5:1 on the
// base, so an underline drawn in it would be invisible; those cells take the
// plain bright Text instead. No new role either way.
func cursorColor(c color.Color) color.Color {
	if c == colGone {
		return colText
	}
	return c
}

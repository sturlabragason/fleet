package ui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/theme"
)

// Ghost tile borders (ADR-342), one per shape in the state table. Every
// glyph is one cell wide; lipgloss cycles a multi-rune edge along its side,
// which draws the camo dither and the torn row.
var ghostBorders = map[string]lipgloss.Border{
	theme.BorderBrackets: {
		Top: " ", Bottom: " ", Left: " ", Right: " ",
		TopLeft: "┌", TopRight: "┐", BottomLeft: "└", BottomRight: "┘",
	},
	theme.BorderHeavy:  lipgloss.ThickBorder(),
	theme.BorderDouble: lipgloss.DoubleBorder(),
	theme.BorderCamo: {
		Top: "░ ", Bottom: " ░", Left: "░ ", Right: " ░",
		TopLeft: "░", TopRight: "░", BottomLeft: "░", BottomRight: "░",
	},
	theme.BorderTorn: {
		Top: "─", Bottom: "──╴ ╶─╴  ╶", Left: "│", Right: "││╵ ╷│",
		TopLeft: "┌", TopRight: "┐", BottomLeft: "└", BottomRight: "┘",
	},
	theme.BorderPhantom: {
		Top: "╌", Bottom: "╌", Left: "╎", Right: "╎",
		TopLeft: "┌", TopRight: "┐", BottomLeft: "└", BottomRight: "┘",
	},
}

// unverified is the word a phantom tile shows instead of "unknown": its
// screen can't be read, so it is never drawn as working.
const unverified = "UNVERIFIED"

// tileBorder is the one place a card's border is picked. Classic: rounded,
// thick under the cursor. Ghost: the state's shape from the state table; a
// resting tile under the cursor gets the full thick frame, so the cursor
// still reads. A landed flash (ADR-247) wins in both.
func (m *Model) tileBorder(name, shown string, col color.Color) (lipgloss.Border, color.Color) {
	sel := name == m.sel
	border, bc := lipgloss.RoundedBorder(), col
	if sel {
		border, bc = lipgloss.ThickBorder(), cursorColor(col)
	}
	if m.style.Ghost {
		shape := theme.StateOf(shown).Border
		if !sel || shape != theme.BorderBrackets {
			border = ghostBorders[shape]
		}
	}
	if m.flashing(name) { // landed: double wins over the cursor's thick border
		border, bc = lipgloss.DoubleBorder(), colWorking
	}
	return border, bc
}

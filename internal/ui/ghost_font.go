package ui

import "strings"

// The title cards' big type (ADR-342): letters drawn on a 5-pixel-high
// grid and folded two pixel rows per cell row into ▀ ▄ █, so a word is 3
// rows tall in any font with block elements. Only the card words' letters
// exist; any other rune is a blank.
var bigFont = map[rune][5]string{
	'A': {".#.", "#.#", "###", "#.#", "#.#"},
	'B': {"##.", "#.#", "##.", "#.#", "##."},
	'C': {".##", "#..", "#..", "#..", ".##"},
	'D': {"##.", "#.#", "#.#", "#.#", "##."},
	'E': {"###", "#..", "##.", "#..", "###"},
	'K': {"#.#", "#.#", "##.", "#.#", "#.#"},
	'L': {"#..", "#..", "#..", "#..", "###"},
	'N': {"#..#", "##.#", "#.##", "#..#", "#..#"},
	'O': {".#.", "#.#", "#.#", "#.#", ".#."},
	'Q': {".#.", "#.#", "#.#", "##.", ".##"},
	'T': {"###", ".#.", ".#.", ".#.", ".#."},
	'U': {"#.#", "#.#", "#.#", "#.#", "###"},
}

// bigType draws word in the big type, each pixel scale cells wide, a blank
// column between letters: 3 rows of equal width.
func bigType(word string, scale int) []string {
	var px [5]strings.Builder
	for i, r := range word {
		g, ok := bigFont[r]
		if !ok {
			g = [5]string{"..", "..", "..", "..", ".."}
		}
		for y := range px {
			if i > 0 {
				px[y].WriteByte('.')
			}
			px[y].WriteString(g[y])
		}
	}
	out := make([]string, 3)
	for row := range out {
		hi := px[2*row].String()
		lo := strings.Repeat(".", len(hi))
		if 2*row+1 < len(px) {
			lo = px[2*row+1].String()
		}
		var b strings.Builder
		for x := range len(hi) {
			b.WriteString(strings.Repeat(halfBlock(hi[x] == '#', lo[x] == '#'), scale))
		}
		out[row] = b.String()
	}
	return out
}

// halfBlock is the cell for an upper and a lower pixel.
func halfBlock(hi, lo bool) string {
	switch {
	case hi && lo:
		return "█"
	case hi:
		return "▀"
	case lo:
		return "▄"
	}
	return " "
}

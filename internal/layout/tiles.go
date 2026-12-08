package layout

// TileGrid is how the overview lays out its agent cards.
type TileGrid struct {
	Cols, Rows int // card grid on screen
	TileW      int // card width including the border
	TileH      int // card height including the border
	Cards      int // cards on screen; the other agents overflow
}

// Tiles fits n agent cards into a w×h area (the overview below its header).
// When every card fits at one of the taller TileSizes, the largest such
// size is used (ADR-238); at the largest the cards grow to fill the whole
// area (ADR-315). Else, when every card fits, it takes the fewest rows that give cards at least
// TileComfortW columns, then stretches them to share the width (up to
// TileMaxW). When they don't, one row is kept for the overflow line and the
// grid uses the narrowest cards; Cards is 0 when not even one row fits.
func (c Config) Tiles(w, h, n int) TileGrid {
	if n <= 0 || w <= 0 {
		return TileGrid{Cols: 1, TileH: c.TileH}
	}
	for i, sz := range c.TileSizes {
		if g, ok := sz.fit(w, h, n); ok {
			if i == 0 {
				return sz.fill(w, h, n, g)
			}
			return g
		}
	}
	maxCols := max(w/c.TileW, 1)
	width := func(cols int) int { return max(min(w/cols, c.TileMaxW), min(w, c.TileW)) }
	need := (n + maxCols - 1) / maxCols
	if fit := h / c.TileH; need <= fit {
		rows := need
		for r := need; r <= min(fit, n); r++ {
			if w/((n+r-1)/r) >= c.TileComfortW {
				rows = r
				break
			}
		}
		cols := (n + rows - 1) / rows
		rows = (n + cols - 1) / cols
		return TileGrid{Cols: cols, Rows: rows, TileW: width(cols), TileH: c.TileH, Cards: n}
	}
	rows := max((h-1)/c.TileH, 0)
	return TileGrid{Cols: maxCols, Rows: rows, TileW: width(maxCols), TileH: c.TileH, Cards: rows * maxCols}
}

// fit lays n cards of this size into w×h: the fewest columns that keep a
// card at most MaxW wide and still fit the height, the rows then evened
// out. false when a card would be narrower than MinW first.
func (s TileSize) fit(w, h, n int) (TileGrid, bool) {
	for cols := min(max((w+s.MaxW-1)/s.MaxW, 1), n); cols <= n && w/cols >= s.MinW; cols++ {
		rows := (n + cols - 1) / cols
		if rows*s.H > h {
			continue
		}
		cols = (n + rows - 1) / rows
		return TileGrid{Cols: cols, Rows: rows, TileW: min(w/cols, s.MaxW), TileH: s.H, Cards: n}, true
	}
	return TileGrid{}, false
}

// fill stretches cards that fit at this size over the whole w×h area
// (ADR-315): of the grids whose cards are at least MinW wide and H tall, the
// one whose card is largest by min(width, 3×height), so cards stay a little
// wider than square on screen; the fewer columns win a tie. g is the
// fallback when no grid qualifies.
func (s TileSize) fill(w, h, n int, g TileGrid) TileGrid {
	best := 0
	for cols := 1; cols <= n; cols++ {
		rows := (n + cols - 1) / cols
		if (n+rows-1)/rows != cols { // the same rows with fewer columns
			continue
		}
		cw, ch := w/cols, h/rows
		if cw < s.MinW || ch < s.H {
			continue
		}
		if score := min(cw, 3*ch); score > best {
			best = score
			g = TileGrid{Cols: cols, Rows: rows, TileW: cw, TileH: ch, Cards: n}
		}
	}
	return g
}

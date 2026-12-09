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
// size is used (ADR-238), never stretched past it (ADR-317). Else, when
// every card fits, it takes the fewest rows that give cards at least
// TileComfortW columns, then stretches them to share the width (up to
// TileMaxW). When they don't, one row is kept for the overflow line and the
// grid uses the narrowest cards; Cards is 0 when not even one row fits.
func (c Config) Tiles(w, h, n int) TileGrid {
	if n <= 0 || w <= 0 {
		return TileGrid{Cols: 1, TileH: c.TileH}
	}
	for _, sz := range c.TileSizes {
		if g, ok := sz.fit(w, h, n); ok {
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

// fit lays n cards of this size into w×h in the fewest rows: as many
// columns as keep a card MinW wide, the columns then evened out over those
// rows and each card capped at MaxW (ADR-317). false when a card would be
// narrower than MinW or the rows do not fit the height.
func (s TileSize) fit(w, h, n int) (TileGrid, bool) {
	cols := min(w/s.MinW, n)
	if cols < 1 {
		return TileGrid{}, false
	}
	rows := (n + cols - 1) / cols
	if rows*s.H > h {
		return TileGrid{}, false
	}
	cols = (n + rows - 1) / rows
	return TileGrid{Cols: cols, Rows: rows, TileW: min(w/cols, s.MaxW), TileH: s.H, Cards: n}, true
}

package layout

import "testing"

func TestTiles(t *testing.T) {
	c := Default
	for _, tc := range []struct {
		name    string
		w, h, n int
		want    TileGrid
	}{
		{"one agent, overview strip: large, capped", 150, 13, 1, TileGrid{Cols: 1, Rows: 1, TileW: 72, TileH: 12, Cards: 1}},
		{"one agent, short strip caps width", 150, 11, 1, TileGrid{Cols: 1, Rows: 1, TileW: 56, TileH: 9, Cards: 1}},
		{"one agent, too short for medium", 150, 8, 1, TileGrid{Cols: 1, Rows: 1, TileW: 48, TileH: 6, Cards: 1}},
		{"five in one row", 150, 6, 5, TileGrid{Cols: 5, Rows: 1, TileW: 30, TileH: 6, Cards: 5}},
		{"five wrap to comfort width", 150, 12, 5, TileGrid{Cols: 3, Rows: 2, TileW: 48, TileH: 6, Cards: 5}},
		{"bug: nine in the 13-row overview", 150, 12, 9, TileGrid{Cols: 5, Rows: 2, TileW: 30, TileH: 6, Cards: 9}},
		{"nine, tall pane: medium", 150, 30, 9, TileGrid{Cols: 3, Rows: 3, TileW: 50, TileH: 9, Cards: 9}},
		{"six, tall pane: medium", 150, 30, 6, TileGrid{Cols: 3, Rows: 2, TileW: 50, TileH: 9, Cards: 6}},
		{"eight, big overview window: large, not stretched", 289, 66, 8, TileGrid{Cols: 4, Rows: 2, TileW: 72, TileH: 12, Cards: 8}},
		{"four, narrow tall pane: 2x2 large", 130, 48, 4, TileGrid{Cols: 2, Rows: 2, TileW: 65, TileH: 12, Cards: 4}},
		{"four, wide pane: one row", 300, 75, 4, TileGrid{Cols: 4, Rows: 1, TileW: 72, TileH: 12, Cards: 4}},
		{"3440x1440 (380x69), thirteen beside the admiral: fewest rows", 285, 63, 13, TileGrid{Cols: 5, Rows: 3, TileW: 57, TileH: 12, Cards: 13}},
		{"3440x1440, six over the full width: one row", 380, 65, 6, TileGrid{Cols: 6, Rows: 1, TileW: 63, TileH: 12, Cards: 6}},
		{"3440x1440, thirty beside the admiral: medium", 285, 63, 30, TileGrid{Cols: 6, Rows: 5, TileW: 47, TileH: 9, Cards: 30}},
		{"five large in one row", 289, 30, 5, TileGrid{Cols: 5, Rows: 1, TileW: 57, TileH: 12, Cards: 5}},
		{"twelve overflow keeps a line", 150, 12, 12, TileGrid{Cols: 5, Rows: 1, TileW: 30, TileH: 6, Cards: 5}},
		{"twenty fit tall", 150, 30, 20, TileGrid{Cols: 4, Rows: 5, TileW: 37, TileH: 6, Cards: 20}},
		{"too short for a card", 150, 2, 20, TileGrid{Cols: 5, Rows: 0, TileW: 30, TileH: 6, Cards: 0}},
		{"narrower than a card", 20, 12, 3, TileGrid{Cols: 1, Rows: 1, TileW: 20, TileH: 6, Cards: 1}},
	} {
		if got := c.Tiles(tc.w, tc.h, tc.n); got != tc.want {
			t.Errorf("%s: Tiles(%d,%d,%d) = %+v, want %+v", tc.name, tc.w, tc.h, tc.n, got, tc.want)
		}
	}
}

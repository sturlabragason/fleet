package layout

import (
	"strconv"
	"testing"
)

func TestStrip(t *testing.T) {
	tail := func(cut int) int { return len("+" + strconv.Itoa(cut)) }
	for _, c := range []struct {
		name   string
		w      int
		widths []int
		want   int
	}{
		{"all fit exactly", 12, []int{5, 5}, 2},
		{"last cut leaves room for +1", 11, []int{5, 5}, 1},
		{"no room for a cell and its mark", 4, []int{5, 5}, 0},
		{"mark needs its own room", 14, []int{5, 5, 5}, 1},
		{"two of three with +1", 16, []int{5, 5, 5}, 2},
		{"empty", 10, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Strip(c.w, 2, c.widths, tail); got != c.want {
				t.Fatalf("Strip(%d, %v) = %d, want %d", c.w, c.widths, got, c.want)
			}
		})
	}
}

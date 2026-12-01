package layout

// Top is how many rows sit above the overview's body: the header, and the
// workstream radar strip under it when it shows (ADR-249).
func Top(strip bool) int {
	if strip {
		return 2
	}
	return 1
}

// Strip is how many of the cells, widths wide and gap apart, fit on one
// line w wide, in order. When some are cut it keeps room for an overflow
// mark tail(cut) wide after a gap; when all fit no mark is needed.
func Strip(w, gap int, widths []int, tail func(cut int) int) int {
	for n := len(widths); n > 0; n-- {
		used := gap * (n - 1)
		for _, cw := range widths[:n] {
			used += cw
		}
		if n < len(widths) {
			used += gap + tail(len(widths)-n)
		}
		if used <= w {
			return n
		}
	}
	return 0
}

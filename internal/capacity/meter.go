package capacity

import (
	"fmt"
	"strconv"
	"time"
)

// Level is how near a used percent is to its limit: 0 calm, 1 warn from
// 80, 2 error from 95. The ACP usage footer and the usage side pane colour
// by it (ADR-151, ADR-330).
func Level(used float64) int {
	switch {
	case used >= 95:
		return 2
	case used >= 80:
		return 1
	}
	return 0
}

// Left is the time from now to t: "3d", "4h56m", "12m"; "" when unknown.
func Left(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := max(t.Sub(now), 0)
	switch {
	case d >= 48*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return strconv.Itoa(int(d/time.Minute)) + "m"
}

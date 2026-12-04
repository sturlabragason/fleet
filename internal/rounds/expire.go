package rounds

import (
	"strings"
	"time"
)

// Listed is one page in `artifact list`.
type Listed struct {
	Name    string
	Updated time.Time
}

// Old is every decide page in list (name, visibility, RFC 3339 time, URL;
// tab-separated) last published before cutoff, except keep (the deck's
// own page, which each round republishes).
func Old(list string, cutoff time.Time, keep string) []Listed {
	var out []Listed
	for l := range strings.SplitSeq(list, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 3 || !strings.HasPrefix(f[0], "decide-") || f[0] == keep {
			continue
		}
		t, err := time.Parse(time.RFC3339, f[2])
		if err != nil || !t.Before(cutoff) {
			continue
		}
		out = append(out, Listed{Name: f[0], Updated: t})
	}
	return out
}

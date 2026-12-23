package prefs

import "github.com/sturlabragason/fleet/internal/conf"

// GraphStaleNote is [graph] stale_note: whether `fleet graph find|show` says
// on stderr that the graph is behind (ADR-282). On unless the file says
// false; an unreadable file is the default.
func GraphStaleNote() bool {
	d, err := conf.ParseFile(Path())
	if err != nil {
		return true
	}
	v, ok := conf.Bool(d["graph"], "stale_note")
	return v || !ok
}

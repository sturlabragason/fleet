package routes

import (
	"strings"
	"time"
)

// SettleAfter is how long a route card's unresolved question with a drafted
// default waits after the card was last updated before the default becomes
// the decision (ADR-241).
const SettleAfter = 7 * 24 * time.Hour

const draftMark = "Drafted default:"

// Settled is one unresolved question Settle turned into its drafted default.
type Settled struct{ Route, Question, Default string }

// Note is the decisions.log line for s, with its undo.
func (s Settled) Note() string {
	return "route " + s.Route + ": settled \"" + s.Question + "\" with the drafted default \"" + s.Default +
		"\"; undo: fleet_route set " + s.Route + " and re-add the question"
}

// Settle drops each `unresolved` entry carrying "Drafted default:" from a
// card whose `updated` date is SettleAfter or more before now, and the key
// once it is empty. Entries without a default, and cards with no or a bad
// date, stay. updated is left alone: settling is not an edit, and a real
// edit later still restarts the clock for what remains. A lock-free read
// comes first, so the usual case writes nothing.
func Settle(home string, now time.Time) ([]Settled, error) {
	rs, err := Load(home)
	if err != nil {
		return nil, err
	}
	due := false
	for i := range rs {
		if len(settleRoute(&rs[i], now)) > 0 {
			due = true
		}
	}
	if !due {
		return nil, nil
	}
	var out []Settled
	err = update(home, func(f *file) error {
		for i := range f.routes {
			out = append(out, settleRoute(&f.routes[i], now)...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// settleRoute settles r's due entries in place and returns them.
func settleRoute(r *Route, now time.Time) []Settled {
	v, ok := r.Extra["unresolved"]
	if !ok {
		return nil
	}
	upd, err := time.ParseInLocation("2006-01-02", r.Updated, now.Location())
	if err != nil || now.Sub(upd) < SettleAfter {
		return nil
	}
	var qs []string
	switch x := v.(type) {
	case []string:
		qs = x
	case string:
		qs = []string{x}
	default:
		return nil
	}
	var keep []string
	var done []Settled
	for _, q := range qs {
		before, after, found := strings.Cut(q, draftMark)
		if d := strings.TrimSpace(after); found && d != "" {
			done = append(done, Settled{r.Name, strings.TrimSpace(before), d})
			continue
		}
		keep = append(keep, q)
	}
	if len(done) == 0 {
		return nil
	}
	if len(keep) == 0 {
		delete(r.Extra, "unresolved")
	} else {
		r.Extra["unresolved"] = keep
	}
	return done
}

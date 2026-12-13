package tips

import (
	"cmp"
	"slices"
	"time"

	"github.com/sturlabragason/fleet/internal/tooluse"
)

// Adoption states of a feature (ADR-335), best first.
const (
	Used      = "used"      // the user, the admiral or an agent used it
	Declined  = "declined"  // the user hid it: never suggested again
	Suggested = "suggested" // shown as a tip or listed in a brief, not used yet
	Never     = "never"     // never surfaced
)

// newFor is how long a feature counts as new in the brief.
const newFor = 7 * 24 * time.Hour

// Row is a feature with its ship date and adoption state.
type Row struct {
	Feature
	Since string    `json:"since,omitempty"` // YYYY-MM-DD from the changelog
	State string    `json:"state"`
	Last  time.Time `json:"last_used,omitzero"`
}

// New reports whether the feature shipped within a week of now.
func (r Row) New(now time.Time) bool {
	d, err := time.ParseInLocation(time.DateOnly, r.Since, now.Location())
	return err == nil && now.Sub(d) < newFor
}

// uses is every use key seen with its last time: the tool-use ledger's
// call names (fleet_wall.deck), tool+argument (fleet_spawn+leader), and the
// tip state's and run ledger's feature keys.
func uses(home string, st *State) map[string]time.Time {
	seen := map[string]time.Time{}
	note := func(k string, t time.Time) {
		if t.After(seen[k]) || seen[k].IsZero() {
			seen[k] = t
		}
	}
	calls, _ := tooluse.Read(home, time.Time{}) // advisory: an unreadable ledger counts nothing
	for _, c := range calls {
		note(c.Name(), c.Time)
		for _, a := range c.Args {
			note(c.Tool+"+"+a, c.Time)
		}
	}
	for k, t := range st.Used {
		note(k, t)
	}
	for k := range LedgerUsed(home) {
		note(k, time.Time{})
	}
	return seen
}

// Adoption is every feature in the registry with its state.
func Adoption(home string, dates map[int]string) []Row {
	return adoption(home, Load(home), dates)
}

func adoption(home string, st *State, dates map[int]string) []Row {
	seen := uses(home, st)
	rows := make([]Row, 0, len(Features))
	for _, f := range Features {
		r := Row{Feature: f, Since: f.Since(dates), State: Never}
		for _, u := range f.Uses {
			if t, ok := seen[u]; ok {
				r.State = Used
				if t.After(r.Last) {
					r.Last = t
				}
			}
		}
		switch {
		case r.State == Used:
		case st.Hidden[f.ID] || f.Tip != "" && st.Hidden[f.Tip]:
			r.State = Declined
		case !st.Surfaced[f.ID].IsZero() || f.Tip != "" && !st.Shown[f.Tip].IsZero():
			r.State = Suggested
		}
		rows = append(rows, r)
	}
	return rows
}

// ForBrief is at most n features the admiral should be using or suggesting:
// not used and not declined, new ones first, then those on by default, each
// group surfaced longest ago first so a long list rotates. It records them
// as surfaced.
func ForBrief(home string, dates map[int]string, n int, now time.Time) []Row {
	st := Load(home)
	var cands []Row
	for _, r := range adoption(home, st, dates) {
		if r.State == Never || r.State == Suggested {
			cands = append(cands, r)
		}
	}
	rank := func(r Row) int {
		switch {
		case r.New(now):
			return 0
		case r.Default == "on":
			return 1
		}
		return 2
	}
	slices.SortStableFunc(cands, func(a, b Row) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		return st.Surfaced[a.ID].Compare(st.Surfaced[b.ID])
	})
	cands = cands[:min(n, len(cands))]
	if len(cands) > 0 {
		for _, r := range cands {
			st.Surfaced[r.ID] = now
		}
		_ = st.Save(home) // advisory: the next brief lists them again
	}
	return cands
}

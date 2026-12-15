package ui

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

// traceMins is how many minutes the ghost tile's output sparkline spans,
// one braille cell a minute (ADR-342).
const traceMins = 12

// trace counts, per minute, the polls in which an agent's screen changed:
// the board's LastChange moved. It costs nothing new: the poll already
// returns LastChange (ADR-342).
type trace struct {
	start, cur int64 // first and latest minute seen (unix minutes)
	n          [traceMins]uint16
	last       time.Time // the LastChange counted last
}

// see advances the trace to minute mn and counts a change when the
// screen moved since the last poll.
func (t *trace) see(mn int64, change time.Time) {
	if mn-t.cur >= traceMins {
		t.n, t.cur = [traceMins]uint16{}, mn
	}
	for t.cur < mn {
		t.cur++
		t.n[t.cur%traceMins] = 0
	}
	if change.After(t.last) {
		t.n[mn%traceMins]++
		t.last = change
	}
}

// sparkLevels are the braille cells of the sparkline, flat to full: the
// flat ⣀ keeps a stalled trace visible as a line.
var sparkLevels = [...]string{"⣀", "⣤", "⣶", "⣿"}

// spark is the last w minutes up to now, oldest first, each cell scaled to
// the busiest minute shown; a minute before the trace began is blank.
func (t *trace) spark(now time.Time, w int) string {
	if t == nil || w <= 0 {
		return ""
	}
	w = min(w, traceMins)
	end := now.Unix() / 60
	counts := make([]int, w)
	top := 0
	for i := range counts {
		mn := end - int64(w-1-i)
		switch {
		case mn < t.start:
			counts[i] = -1
		case mn <= t.cur && t.cur-mn < traceMins:
			counts[i] = int(t.n[mn%traceMins])
		}
		top = max(top, counts[i])
	}
	var b strings.Builder
	for _, c := range counts {
		switch {
		case c < 0:
			b.WriteString(" ")
		case c == 0:
			b.WriteString(sparkLevels[0])
		default:
			b.WriteString(sparkLevels[1+(c*3-1)/top])
		}
	}
	return b.String()
}

// observe records a poll: each agent's trace takes its LastChange, and an
// agent seen for the first time gets the lowest free plate number, in
// order of creation. Agents gone from the board lose both. It runs in
// either style so a switch to ghost shows history at once; it is a map
// lookup per agent.
func (m *Model) observe(as []*board.Agent) {
	if m.traces == nil {
		m.traces, m.plates = map[string]*trace{}, map[string]int{}
	}
	now := m.now()
	mn := now.Unix() / 60
	live := make(map[string]bool, len(as))
	var fresh []*board.Agent
	for _, a := range as {
		live[a.Name] = true
		if t := m.traces[a.Name]; t != nil {
			t.see(mn, a.LastChange)
		} else {
			m.traces[a.Name] = &trace{start: mn, cur: mn, last: a.LastChange}
		}
		if m.plates[a.Name] == 0 {
			fresh = append(fresh, a)
		}
	}
	for n := range m.traces {
		if !live[n] {
			delete(m.traces, n)
			delete(m.plates, n)
		}
	}
	slices.SortFunc(fresh, func(x, y *board.Agent) int {
		return cmp.Or(x.Created.Compare(y.Created), cmp.Compare(x.Name, y.Name))
	})
	used := make(map[int]bool, len(m.plates))
	for _, p := range m.plates {
		used[p] = true
	}
	next := 1
	for _, a := range fresh {
		for used[next] {
			next++
		}
		m.plates[a.Name], used[next] = next, true
	}
}

package recall

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// BurstOpts feeds Burst.
type BurstOpts struct {
	Home       string
	Start, End time.Time
	Board      Board
}

// Burst is the token-free summary `fleet burst stop` prints (ADR-248): how
// long the burst ran, what landed (done reports, by area, as in the day
// digest), which asks were answered, and which agents were spawned. Its
// first line is the whole burst in one line (ADR-271).
func Burst(o BurstOpts) string {
	reports := Reports(o.Home)
	landed := doneByArea(reports, o.Start, o.End, o.Board.Dirs)
	answered, open := burstAsks(reports, o)
	spawned := burstSpawned(o)

	var b strings.Builder
	fmt.Fprintf(&b, "burst %s (%s → %s) · %d landed, %d answered, %d spawned\n", Elapsed(o.End.Sub(o.Start)),
		o.Start.Format("15:04"), o.End.Format("15:04"), count(landed), len(answered), len(spawned))

	fmt.Fprintf(&b, "\n## Landed (%d)\n", count(landed))
	writeAreas(&b, landed)

	fmt.Fprintf(&b, "\n## Answered (%d)\n", len(answered))
	writeList(&b, answered)
	if open > 0 {
		fmt.Fprintf(&b, "%d still open (fleet day)\n", open)
	}

	fmt.Fprintf(&b, "\n## Spawned (%d)\n", len(spawned))
	writeList(&b, spawned)
	return b.String()
}

// Elapsed is a count-up: 45s, 23m, 1h05m.
func Elapsed(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func count(areas map[string][]entry) int {
	n := 0
	for _, ls := range areas {
		n += len(ls)
	}
	return n
}

// burstAsks are the agents' questions and blocks filed in the burst that
// were answered: a later report from the same agent, or the board no longer
// shows the ask open. open counts the rest; fleet's own notices are no asks.
func burstAsks(reports []Msg, o BurstOpts) (answered []string, open int) {
	onBoard := map[string]Agent{}
	for _, a := range o.Board.Agents {
		onBoard[a.Name] = a
	}
	for i, m := range reports {
		st := m.State()
		if (st != "question" && st != "blocked") || m.T.Before(o.Start) || m.T.After(o.End) {
			continue
		}
		body := strings.TrimSpace(strings.TrimPrefix(firstLine(m.Text), st+":"))
		if FleetNotice(body) {
			continue
		}
		// No later report: this is the agent's latest, so the board's open
		// flag is about this ask.
		a, live := onBoard[m.From]
		if laterFrom(reports[i+1:], m.From) || (live && !a.Open) {
			answered = append(answered, fmt.Sprintf("%s %s %s: %s", stamp(m.T, o.End), m.From, st, clip(body, 140)))
			continue
		}
		open++
	}
	return answered, open
}

func laterFrom(ms []Msg, from string) bool {
	for _, m := range ms {
		if m.From == from {
			return true
		}
	}
	return false
}

// burstSpawned lists the agents created in the burst, oldest first.
func burstSpawned(o BurstOpts) []string {
	type sp struct {
		at   time.Time
		name string
	}
	var ss []sp
	for n, t := range o.Board.Created {
		if !t.Before(o.Start) && !t.After(o.End) {
			ss = append(ss, sp{t, n})
		}
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].at.Before(ss[j].at) })
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, fmt.Sprintf("%s %s (%s)", stamp(s.at, o.End), s.name, Area(o.Board.Dirs[s.name])))
	}
	return out
}

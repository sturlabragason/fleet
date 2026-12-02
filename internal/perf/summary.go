package perf

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"text/tabwriter"
	"time"
)

// Keys are the fields `fleet perf --by` groups replies by.
var Keys = map[string]func(Reply) string{
	"instr":   func(r Reply) string { return r.Instr },
	"model":   func(r Reply) string { return r.Model },
	"kind":    func(r Reply) string { return r.Kind },
	"admiral": func(r Reply) string { return r.Admiral },
	"day":     func(r Reply) string { return r.T.Local().Format(time.DateOnly) },
	"week":    func(r Reply) string { y, w := r.T.Local().ISOWeek(); return fmt.Sprintf("%d-W%02d", y, w) },
}

// Row is one group of replies.
type Row struct {
	Key         string        `json:"key"`
	From        time.Time     `json:"from"` // the group's first reply
	Sessions    int           `json:"sessions"`
	Replies     int           `json:"replies"`
	Words       float64       `json:"median_words"`
	P90Words    int           `json:"p90_words"`
	Lines       float64       `json:"mean_lines"`
	Over        int           `json:"over_budget"`  // replies over Budget lines
	BulletShare float64       `json:"bullet_share"` // bullet lines of all lines
	Spawns      int           `json:"spawns"`       // user requests that led to a spawn
	ToSpawn     time.Duration `json:"median_to_spawn"`
}

// Summarize groups replies by key, oldest group first, so a change of
// instructions or model reads top to bottom in the order it happened.
func Summarize(rs []Reply, key func(Reply) string) []Row {
	groups := map[string][]Reply{}
	for _, r := range rs {
		k := key(r)
		if k == "" {
			k = "-"
		}
		groups[k] = append(groups[k], r)
	}
	out := make([]Row, 0, len(groups))
	for k, g := range groups {
		out = append(out, summarize(k, g))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].From.Equal(out[j].From) {
			return out[i].From.Before(out[j].From)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func summarize(k string, g []Reply) Row {
	row := Row{Key: k, Replies: len(g), From: g[0].T}
	sessions := map[string]bool{}
	words := make([]int, 0, len(g))
	var lines, bullets int
	var spawns []time.Duration
	for _, r := range g {
		if r.T.Before(row.From) {
			row.From = r.T
		}
		sessions[r.Session] = true
		words = append(words, r.Words)
		lines += r.Lines
		bullets += r.Bullets
		if r.Over() {
			row.Over++
		}
		if r.Spawned && r.Kind == "user" {
			spawns = append(spawns, r.ToSpawn)
		}
	}
	slices.Sort(words)
	row.Sessions, row.Spawns = len(sessions), len(spawns)
	row.Words = medianInt(words)
	row.P90Words = words[(len(words)-1)*9/10]
	row.Lines = float64(lines) / float64(len(g))
	if lines > 0 {
		row.BulletShare = float64(bullets) / float64(lines)
	}
	if len(spawns) > 0 {
		slices.Sort(spawns)
		row.ToSpawn = spawns[len(spawns)/2]
	}
	return row
}

func medianInt(xs []int) float64 {
	m := len(xs) / 2
	if len(xs)%2 == 1 {
		return float64(xs[m])
	}
	return float64(xs[m-1]+xs[m]) / 2
}

// Write prints rows as a table. OVER is the share of replies over Budget
// lines; TO SPAWN is the median time from a user request to its first
// fleet_spawn call.
func Write(w io.Writer, rows []Row) error {
	if len(rows) == 0 {
		_, err := io.WriteString(w, "no admiral replies found\n")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "GROUP\tFROM\tSESSIONS\tREPLIES\tWORDS\tP90\tLINES\tOVER %d\tBULLETS\tSPAWNS\tTO SPAWN\t\n", Budget)
	for _, r := range rows {
		toSpawn := "-"
		if r.Spawns > 0 {
			toSpawn = r.ToSpawn.Round(time.Second).String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%.0f\t%d\t%.1f\t%.0f%%\t%.0f%%\t%d\t%s\t\n",
			r.Key, r.From.Local().Format("01-02 15:04"), r.Sessions, r.Replies, r.Words, r.P90Words, r.Lines,
			100*float64(r.Over)/float64(r.Replies), 100*r.BulletShare, r.Spawns, toSpawn)
	}
	return tw.Flush()
}

// Package followup is the follow-up pass (ADR-268): while the user is
// active, fleet looks at the work it started for them and lists, in one
// short report to the admiral, each piece that stalled on its way from
// requested to running, done, merged, pushed and released, with the next
// step. Fleet's own records are the inputs; this package only ranks,
// renders and remembers what it last told, so a list that did not change
// is not sent again.
package followup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
)

// Stages of a piece of work, in order.
const (
	Requested = "requested"
	Running   = "running"
	Done      = "done"
	Merged    = "merged"
	Pushed    = "pushed"
)

// Item is one stalled piece of work.
type Item struct {
	// Key names the work across passes, e.g. "agent:<name>" or
	// "repo:<path>:push"; the same Key and Stuck is the same news, so Stuck
	// holds no count that changes while the stall lasts (What may).
	Key string `json:"key"`
	// Area is the repo, route or context it belongs to.
	Area string `json:"area"`
	What string `json:"what"`
	// Stage is the last stage it reached.
	Stage string `json:"stage"`
	// Stuck says what has not happened, e.g. "not merged".
	Stuck string `json:"stuck"`
	Next  string `json:"next"`
	// You is set when only the user can take the next step; the admiral
	// takes the rest itself.
	You bool `json:"you,omitempty"`
	// Since is when it stalled.
	Since time.Time `json:"since"`
	// Thread is the thread it belongs to: fleet asks the threads
	// extension to resurface it when the item is news.
	Thread string `json:"thread,omitempty"`
}

// Line is the item on one line.
func (i Item) Line(now time.Time) string {
	who := ""
	if i.You {
		who = "[you] "
	}
	age := ""
	if !i.Since.IsZero() {
		age = " for " + Age(now.Sub(i.Since))
	}
	return fmt.Sprintf("- %s%s: %s: %s, %s%s; next: %s", who, i.Area, cut(i.What, 70), i.Stage, i.Stuck, age, i.Next)
}

// Age is d as "40m", "5h" or "3d".
func Age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func cut(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// Rank drops later items with a Key already seen and orders the rest: the
// user's first, then the oldest stall first.
func Rank(items []Item) []Item {
	seen := map[string]bool{}
	var out []Item
	for _, it := range items {
		if !seen[it.Key] {
			seen[it.Key] = true
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b Item) int {
		if a.You != b.You {
			if a.You {
				return -1
			}
			return 1
		}
		return a.Since.Compare(b.Since)
	})
	return out
}

// Render is the report: a head line, then at most limit items, then a
// count of the rest. "" for no items.
func Render(items []Item, now time.Time, limit int) string {
	items = Rank(items)
	if len(items) == 0 {
		return ""
	}
	you := 0
	for _, it := range items {
		if it.You {
			you++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "follow-up: %d stalled, %d need the user. Take the rest yourself; tell the user only the [you] lines.\n", len(items), you)
	for n, it := range items {
		if n == limit {
			fmt.Fprintf(&b, "(%d more, the newest stalls)\n", len(items)-n)
			break
		}
		b.WriteString(it.Line(now) + "\n")
	}
	return b.String()
}

// state is <home>/followup.json: when the last pass ran and what it found,
// by Key.
type state struct {
	At   time.Time         `json:"at"`
	Told map[string]string `json:"told"`
}

func statePath(home string) string { return filepath.Join(home, "followup.json") }

// Due reports whether a pass is due: none ran in the last every.
func Due(home string, now time.Time, every time.Duration) bool {
	st, err := load(home)
	return err != nil || now.Sub(st.At) >= every
}

// News records a pass and returns the items the last pass did not find
// stuck the same way. Items that cleared up are dropped from the record,
// so one that stalls again later is news again.
func News(home string, items []Item, now time.Time) ([]Item, error) {
	st, err := load(home)
	if err != nil {
		st = state{} // an unreadable record only makes everything news once
	}
	told := map[string]string{}
	var news []Item
	for _, it := range items {
		if old, ok := st.Told[it.Key]; !ok || old != it.Stuck {
			news = append(news, it)
		}
		told[it.Key] = it.Stuck
	}
	return news, save(home, state{At: now, Told: told})
}

func load(home string) (state, error) {
	data, err := os.ReadFile(statePath(home))
	if errors.Is(err, os.ErrNotExist) {
		return state{}, nil
	}
	if err != nil {
		return state{}, fmt.Errorf("read follow-up state: %w", err)
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return state{}, fmt.Errorf("parse follow-up state: %w", err)
	}
	return st, nil
}

func save(home string, st state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encode follow-up state: %w", err)
	}
	if err := fsx.WriteFile(statePath(home), data, 0o600); err != nil {
		return fmt.Errorf("write follow-up state: %w", err)
	}
	return nil
}

package todolist

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// The admiral's list follows its task store (ADR-344 b): a line that names
// task ids ("[1a2b3c4d]") is ticked once none of them is open, and a line
// whose ids a later open line repeats is the older wording of it.

var idRe = regexp.MustCompile(`\[([0-9a-f]{8})\]`)

// IDs is the task ids a line's text names, in order, each once.
func IDs(text string) []string {
	var out []string
	for _, m := range idRe.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// Tick is one open line Tidy ticks: its text and why.
type Tick struct{ Text, Why string }

// Tidy finds the open lines of the list at path that name only closed task
// ids (open says which ids are open) and the older of two open lines with
// the same ids, and ticks them when apply is set. only, when not "", limits
// it to the lines that name that id. A list with no file has nothing to do.
func Tidy(path string, open func(id string) bool, only string, apply bool) ([]Tick, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read todo list: %w", err)
	}
	lines := strings.Split(string(b), "\n")
	var ticks []Tick
	later := map[string]bool{} // id sets of open lines below this one
	for i := len(lines) - 1; i >= 0; i-- {
		m := box.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if m == nil || m[2] != " " {
			continue
		}
		ids := IDs(m[3])
		if len(ids) == 0 || (only != "" && !slices.Contains(ids, only)) {
			continue
		}
		why := ""
		if !slices.ContainsFunc(ids, open) {
			why = "closed: " + strings.Join(ids, " ")
		} else if key := strings.Join(ids, " "); later[key] {
			why = "duplicate of a newer line"
		} else {
			later[key] = true
		}
		if why == "" {
			continue
		}
		ticks = append(ticks, Tick{Text: strings.TrimSpace(m[3]), Why: why})
		lines[i] = strings.Replace(lines[i], "[ ]", "[x]", 1)
	}
	slices.Reverse(ticks)
	if !apply || len(ticks) == 0 {
		return ticks, nil
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		return nil, fmt.Errorf("tick todo list: %w", err)
	}
	return ticks, nil
}

// Recent is the list's open leaves (open items with no open item nested
// under them), the ones rank puts first, then the rest newest first (a list
// files each item at the end of its project), at most limit (0 all).
// rank returns a sort key, higher first, or 0 for no preference; skip
// drops a line from view and counts it in hidden. The items come flat
// (depth 0).
func (l List) Recent(limit int, rank func(text string) int64, skip func(text string) bool) (out List, more, hidden int) {
	for n, i := range slices.Backward(l) {
		switch {
		case i.Done || openUnder(l, n) || emptied(l, n):
			continue
		case skip(i.Text):
			hidden++
			continue
		}
		out = append(out, Item{Text: i.Text})
	}
	slices.SortStableFunc(out, func(a, b Item) int {
		ra, rb := rank(a.Text), rank(b.Text)
		switch {
		case ra > rb:
			return -1
		case ra < rb:
			return 1
		}
		return 0
	})
	if limit > 0 && len(out) > limit {
		return out[:limit], len(out) - limit, hidden
	}
	return out, 0, hidden
}

// emptied reports whether item n is a heading (no ids) whose nested items
// are all ticked: a project the closed tasks left empty.
func emptied(l List, n int) bool {
	return n+1 < len(l) && l[n+1].Depth > l[n].Depth && len(IDs(l[n].Text)) == 0
}

// openUnder reports whether item n has an open item nested under it.
func openUnder(l List, n int) bool {
	for j := n + 1; j < len(l) && l[j].Depth > l[n].Depth; j++ {
		if !l[j].Done {
			return true
		}
	}
	return false
}

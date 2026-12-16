// Package todolist reads the one nested, in-order todo list each agent and
// each admiral works from (ADR-283): a markdown checklist on disk under the
// fleet home, where indentation nests a step under its parent and file
// order is the order of work. Fleet seeds an agent's list at spawn, refuses
// its done while a box is open and shows the list in fleet_info,
// fleet_status and the admiral's brief.
package todolist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Item is one checklist line: its nesting depth (0 top level), whether it
// is ticked and its text.
type Item struct {
	Depth int
	Done  bool
	Text  string
}

// List is a todo list's items in file order.
type List []Item

// AgentPath is agent name's list.
func AgentPath(home, name string) string { return filepath.Join(home, "todo", name+".md") }

// AdmiralPath is admiral name's own list.
func AdmiralPath(home, name string) string {
	return filepath.Join(home, "todo", "admiral", name+".md")
}

var box = regexp.MustCompile(`^([ \t]*)[-*+] \[([ xX])\] ?(.*)$`)

// Parse reads the checklist lines of a markdown text; other lines are
// prose and ignored. A tab or two spaces is one level of nesting.
func Parse(text string) List {
	var l List
	for line := range strings.SplitSeq(text, "\n") {
		m := box.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		ind := strings.Count(m[1], "\t")*2 + strings.Count(m[1], " ")
		l = append(l, Item{Depth: ind / 2, Done: m[2] != " ", Text: strings.TrimSpace(m[3])})
	}
	return l
}

// Read is the list at path; ok is false when there is no file.
func Read(path string) (l List, ok bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read todo list: %w", err)
	}
	return Parse(string(b)), true, nil
}

// Seed writes a fresh list for owner at path with goal as its one open
// item, replacing any list a previous agent of that name left.
func Seed(path, owner, goal string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("todo list dir: %w", err)
	}
	text := "# Todo: " + owner + "\n\n- [ ] " + goal + "\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return fmt.Errorf("seed todo list: %w", err)
	}
	return nil
}

// Add files each item as an open task box under its area and project
// headings (Entry), creating the list for owner when there is none, and
// skips an item the list already has, ticked or not, and one whose task
// ids an open line already names (ADR-344 b). A handoff carries the
// old admiral's open items to the fresh one this way (ADR-319).
func Add(path, owner string, items []Entry) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read todo list: %w", err)
	}
	text := string(b)
	if text == "" {
		text = "# Todo: " + owner + "\n\n"
	}
	have, openID := map[string]bool{}, map[string]bool{}
	for _, i := range Parse(text) {
		have[i.Text] = true
		for _, id := range IDs(i.Text) {
			openID[id] = openID[id] || !i.Done
		}
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	added := false
	for _, e := range items {
		it := strings.Join(strings.Fields(e.Text), " ")
		ids := IDs(it)
		if it == "" || have[it] || (len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return !openID[id] })) {
			continue
		}
		have[it], added = true, true
		for _, id := range ids {
			openID[id] = true
		}
		lines = file(lines, e.Place, it)
	}
	if !added {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("todo list dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return fmt.Errorf("add to todo list: %w", err)
	}
	return nil
}

// Open is the items not ticked yet, in order.
func (l List) Open() List {
	var o List
	for _, i := range l {
		if !i.Done {
			o = append(o, i)
		}
	}
	return o
}

// OpenAtDone is the items a done report leaves open: Open, except that the
// first item, when it is still goal, the line fleet seeded the list with,
// counts as ticked by the done once every item nested under it is ticked
// (#65).
func (l List) OpenAtDone(goal string) List {
	if len(l) == 0 || l[0].Done || l[0].Text != goal {
		return l.Open()
	}
	n := 1
	for n < len(l) && l[n].Depth > l[0].Depth {
		if !l[n].Done {
			return l.Open()
		}
		n++
	}
	return l[n:].Open()
}

// Summary is "N/M open, next: <first open item>", or "all M done".
func (l List) Summary() string {
	o := l.Open()
	if len(o) == 0 {
		return fmt.Sprintf("all %d done", len(l))
	}
	return fmt.Sprintf("%d/%d open, next: %s", len(o), len(l), o[0].Text)
}

// Lines renders the list as checklist lines, at most limit of them (0 all),
// with a "… N more" line when cut.
func (l List) Lines(limit int) []string {
	var out []string
	for n, i := range l {
		if limit > 0 && n == limit {
			out = append(out, fmt.Sprintf("… %d more", len(l)-n))
			break
		}
		mark := " "
		if i.Done {
			mark = "x"
		}
		out = append(out, strings.Repeat("  ", i.Depth)+"- ["+mark+"] "+i.Text)
	}
	return out
}

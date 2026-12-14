package todolist

import (
	"slices"
	"strings"
	"unicode"
)

// Entry is one item to add and its place in the list's three-level tree,
// area → project → task: Place is "area.project" (a task CLI project such as
// "acme.2-wave1-billing"), matched by word against the area and project
// headings already in the list. An empty Place files the item under the
// project heading it shares the most words with, else under Inbox.
type Entry struct{ Place, Text string }

// Inbox is the area and project an item no heading fits goes under.
const Inbox = "inbox"

// file inserts text as a task line in lines under its place, adding the
// area and project headings it needs.
func file(lines []string, place, text string) []string {
	task := "    - [ ] " + text
	area, project, _ := strings.Cut(place, ".")
	if area == "" {
		if pi := guess(lines, text); pi >= 0 {
			return slices.Insert(lines, blockEnd(lines, pi), task)
		}
		area = Inbox
	}
	if project == "" {
		project = Inbox
	}
	ai := find(lines, 0, 0, len(lines), area)
	if ai < 0 {
		return append(lines, "- [ ] "+title(area), "  - [ ] "+title(project), task)
	}
	end := blockEnd(lines, ai)
	pi := find(lines, 1, ai+1, end, project)
	if pi < 0 {
		return slices.Insert(lines, end, "  - [ ] "+title(project), task)
	}
	return slices.Insert(lines, blockEnd(lines, pi), task)
}

// boxAt is the checklist line i's depth and text; ok is false for prose.
func boxAt(lines []string, i int) (depth int, text string, ok bool) {
	l := Parse(lines[i])
	if len(l) != 1 {
		return 0, "", false
	}
	return l[0].Depth, l[0].Text, true
}

// heading is whether box i has a box nested under it: a plain task at
// depth 0 or 1, such as an item of a flat list, is no area or project.
func heading(lines []string, i int) bool {
	d, _, _ := boxAt(lines, i)
	for j := i + 1; j < len(lines); j++ {
		if dj, _, ok := boxAt(lines, j); ok {
			return dj > d
		}
	}
	return false
}

// find is the index of the heading at depth in lines[from:to] that shares
// the most words with name, -1 when none shares one.
func find(lines []string, depth, from, to int, name string) int {
	var at []int
	var names []string
	for i := from; i < to; i++ {
		if d, t, ok := boxAt(lines, i); ok && d == depth && heading(lines, i) {
			at, names = append(at, i), append(names, t)
		}
	}
	if b := Best(name, names); b >= 0 {
		return at[b]
	}
	return -1
}

// guess is the index of the project heading (depth 1 with tasks) whose own and area's
// words share the most with text, -1 when none shares one.
func guess(lines []string, text string) int {
	var at []int
	var names []string
	area := ""
	for i := range lines {
		d, t, ok := boxAt(lines, i)
		switch {
		case !ok:
		case d == 0:
			area = t
		case d == 1 && heading(lines, i):
			at, names = append(at, i), append(names, area+" "+t)
		}
	}
	if b := Best(text, names); b >= 0 {
		return at[b]
	}
	return -1
}

// blockEnd is the index just past the last box nested under box i, or past
// the indented prose under that box.
func blockEnd(lines []string, i int) int {
	d, _, _ := boxAt(lines, i)
	end := i + 1
	for j := i + 1; j < len(lines); j++ {
		dj, _, ok := boxAt(lines, j)
		switch {
		case ok && dj <= d:
			return end
		case ok:
			end = j + 1
		case strings.TrimSpace(lines[j]) != "" && len(lines[j])-len(strings.TrimLeft(lines[j], " \t")) > 2*d:
			end = j + 1
		}
	}
	return end
}

// title is a heading for a project slug: "2-wave1-billing" is "Wave1 billing".
func title(slug string) string {
	s := strings.TrimLeft(slug, "0123456789")
	if s == "" || s[0] != '-' {
		s = slug
	}
	s = strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(s))
	r := []rune(s)
	if len(r) == 0 {
		return slug
	}
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// Best is the index of the name that shares the most words with query, the
// first on a tie, -1 when none shares one. Words are folded to ASCII
// ("Bjørnsen" matches "bjornsen"); numbers, short words and the words of item
// kinds do not count.
func Best(query string, names []string) int {
	q := words(query)
	best, at := 0, -1
	for i, n := range names {
		s := 0
		for w := range words(n) {
			if q[w] {
				s++
			}
		}
		if s > best {
			best, at = s, i
		}
	}
	return at
}

var fold = strings.NewReplacer("ø", "o", "æ", "ae", "å", "a", "ð", "d", "þ", "th", "á", "a", "é", "e",
	"í", "i", "ó", "o", "ú", "u", "ý", "y", "ö", "o", "ä", "a", "ü", "u")

var stop = map[string]bool{"the": true, "and": true, "for": true, "with": true, "from": true, "that": true,
	"this": true, "after": true, "what": true, "whats": true, "have": true, "into": true, "then": true,
	"when": true, "sent": true, "other": true, "user": true, "ask": true, "promise": true, "request": true,
	"issue": true, "agent": true, "pass": true, "not": true, "are": true, "was": true}

func words(s string) map[string]bool {
	w := map[string]bool{}
	for _, f := range strings.FieldsFunc(fold.Replace(strings.ToLower(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(f) >= 3 && !stop[f] && strings.Trim(f, "0123456789") != "" {
			w[f] = true
		}
	}
	return w
}

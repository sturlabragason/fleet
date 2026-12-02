package adr

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Entry is one ADR as the index lists it (ADR-264).
type Entry struct {
	N      int
	Title  string
	Status string // "accepted", "proposed", "replaced by ADR-M", "superseded in part"
	Gist   string // the first sentence of its decision, cut short
}

// lineMax caps an index line in runes; a gist gets what the title leaves
// and is dropped below gistMin, so the index stays under 10k tokens.
const (
	lineMax = 150
	gistMin = 30
)

var (
	boldTitle    = regexp.MustCompile(`^\*\*ADR-\d+[:.]\s*(.*?)\*\*`)
	decisionLine = regexp.MustCompile(`^(\*\*Decisions?[.:]?\*\*|Decisions?[:,])\s*`)
	replacedBy   = regexp.MustCompile(`(?i)\b(?:replaced|superseded) by (ADR-\d+)`)
	replaces     = regexp.MustCompile(`(?i)\breplaces (ADR-\d+(?:(?:,| and) ADR-\d+)*)`)
	adrRef       = regexp.MustCompile(`ADR-(\d+)`)
	sentenceEnd  = regexp.MustCompile(`[.;](\s|$)`)
	itemMark     = regexp.MustCompile(`^(\s*([-*]|\([a-z0-9]+\)|[0-9]+\.)\s+)+(\*[^*]+\*\s*)?`)
)

// Entries returns the ADRs text declares, in file order. An entry is a line
// entry matches; its body runs to the next entry, heading or rule.
func Entries(text string, entry *regexp.Regexp) []Entry {
	lines := strings.Split(text, "\n")
	var out []Entry
	cur := -1
	pending := false // a Decision label with its text on the next lines
	replacer := map[int]int{}
	for _, l := range lines {
		if m := entry.FindStringSubmatch(l); m != nil && entry.FindStringIndex(l)[0] == 0 {
			n, _ := strconv.Atoi(m[1]) // the entry pattern's group is digits
			out = append(out, Entry{N: n, Title: title(l), Status: status(l)})
			cur = len(out) - 1
			if r := replaces.FindStringSubmatch(l); r != nil {
				for _, ref := range adrRef.FindAllStringSubmatch(r[1], -1) {
					old, _ := strconv.Atoi(ref[1]) // adrRef's group is digits
					replacer[old] = n
				}
			}
			out[cur].Gist, pending = decisionGist(l, false)
			continue
		}
		if strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "---" {
			cur = -1
			continue
		}
		if cur >= 0 && out[cur].Gist == "" {
			out[cur].Gist, pending = decisionGist(l, pending)
		}
	}
	for i, e := range out {
		if by, ok := replacer[e.N]; ok && e.Status == "accepted" {
			out[i].Status = fmt.Sprintf("replaced by ADR-%d", by)
		}
	}
	return out
}

func title(l string) string {
	if m := boldTitle.FindStringSubmatch(l); m != nil {
		return strings.TrimSpace(m[1])
	}
	return strings.TrimSpace(l)
}

func status(l string) string {
	low := strings.ToLower(l)
	switch m := replacedBy.FindStringSubmatch(l); {
	case strings.Contains(low, "superseded in part"):
		return "superseded in part"
	case m != nil:
		return "replaced by " + m[1]
	case strings.Contains(low, "— proposed"):
		return "proposed"
	}
	return "accepted"
}

// decisionGist is the gist line l gives: the text after a Decision label, or
// with pending (the label stood alone) l's own text. The bool says the
// label was found with nothing after it.
func decisionGist(l string, pending bool) (string, bool) {
	if g := decisionLine.FindStringIndex(l); g != nil {
		l, pending = l[g[1]:], true
	} else if !pending {
		return "", false
	}
	l = strings.TrimSpace(itemMark.ReplaceAllString(l, ""))
	if l == "" {
		return "", pending
	}
	if loc := sentenceEnd.FindStringIndex(l); loc != nil {
		l = l[:loc[0]]
	}
	return l, false
}

// clip cuts s to at most n runes at a word, marking the cut with "…".
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n-1])
	if i := strings.LastIndexByte(cut, ' '); i > len(cut)/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,:(") + "…"
}

// RenderIndex is the index file at index for entries read from file: a
// header that says how to use and regenerate it, then one line per ADR.
func RenderIndex(file, index string, entries []Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# ADR index\n\n")
	fmt.Fprintf(&b, "Generated from %s by `make adr-index` (`fleet adr index --write`); CI fails when it is stale. Do not edit by hand.\n\n", file)
	fmt.Fprintf(&b, "One line per ADR in file order: number, status, title, gist of the decision. Find the ADRs you need here (`grep -i <word> %s`), then read one at a time with `fleet design ADR-N`, never the whole of %s.\n\n", index, file)
	for _, e := range entries {
		line := fmt.Sprintf("- ADR-%d [%s] %s", e.N, e.Status, e.Title)
		if room := lineMax - len([]rune(line)) - 2; e.Gist != "" && room >= gistMin {
			line += ": " + clip(e.Gist, room)
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

package mcp

// Reply shaping (ADR-239): the admiral's big-reply tools take limit, query,
// detail and, for fleet_status, fields, and the server applies them, so a
// normal reply stays small enough to stay inline. Server.call applies it
// after the handler, by tool name, so an extension's tool (fleet_thread
// action=list) and anything that calls s.call get it too. Every cut says
// what was left out and how to get it.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	detailName    = "name"
	detailSummary = "summary"
	detailFull    = "full"
	// summaryWidth is where detail=summary cuts an item line.
	summaryWidth = 120
)

// shapeArgs are the shaping arguments of one call; Limit nil means the
// tool's default.
type shapeArgs struct {
	Fields []string
	Limit  *int
	Query  string
	Detail string
}

// limitOr is the item limit, def when the call set none; 0 for none.
func (sa shapeArgs) limitOr(def int) int {
	if sa.Limit != nil {
		return max(*sa.Limit, 0)
	}
	return def
}

// words are the query's words, lower case.
func (sa shapeArgs) words() []string { return strings.Fields(strings.ToLower(sa.Query)) }

// section is how a "## " section of a reply is shaped: whole leaves it as
// is, nolimit cuts nothing from it, tail keeps its last items (newest last).
type section struct{ whole, tail, nolimit bool }

// shapeSpec is one shapeable tool. Items are the lines item matches, with
// the indented lines after them; every other line is a header and stays.
type shapeSpec struct {
	// on says whether this call is shaped; nil: always.
	on func(a args) bool
	// table: the handler shapes its own " | " table from a.shape.
	table bool
	// ownLimit, ownQuery: the handler already serves that argument.
	ownLimit, ownQuery bool
	// check refuses a combination before the handler runs.
	check  func(a args, sa shapeArgs) error
	limit  int
	detail string
	item   *regexp.Regexp
	// keep marks items a default or explicit limit never cuts.
	keep     func(item string) bool
	sections map[string]section
	// heads are the reply's own other "## " headers: a whole section
	// (free text such as a handoff) ends only at one of these or a
	// sections key, so a heading inside it doesn't split it.
	heads []string
}

var (
	stampItem  = regexp.MustCompile(`^\d{4}-\d\d-\d\d[ T]\d\d:\d\d`)
	briefItem  = regexp.MustCompile(`^(\[[0-9a-f]{8}\] |\d{4}-\d\d-\d\d[ T]\d\d:\d\d|- )`)
	threadItem = regexp.MustCompile(`^\S+ \[[a-z ]+\] `)
)

// shapes are the shapeable tools. fleet_thread comes from an extension;
// its list is shaped here without it knowing.
var shapes = map[string]shapeSpec{
	"fleet_status": {on: func(a args) bool { return a.Plan == "" }, table: true, limit: 25, detail: detailFull},
	"fleet_reports": {ownLimit: true, detail: detailFull, item: stampItem, check: func(a args, sa shapeArgs) error {
		if (sa.Query != "" || sa.Detail != "" && sa.Detail != detailFull) && !a.All {
			return fmt.Errorf("query and detail need all=true: unread reports are all shown in full and marked read")
		}
		return nil
	}},
	"fleet_brief": {on: func(a args) bool { return a.File == "" }, limit: 5, detail: detailSummary, item: briefItem,
		sections: map[string]section{
			"## Handoff": {whole: true}, "## Where you left off": {whole: true}, "## Standing user rules": {whole: true},
			"## Unread reports": {nolimit: true}, "## Pinned": {tail: true}, "## Notes": {tail: true},
			"## Open asks": {}, "## Quiet": {},
		},
		heads: []string{"## Agents", "## Routes", "## Handovers"}},
	"fleet_recall": {ownLimit: true, ownQuery: true, detail: detailSummary, item: stampItem},
	"fleet_thread": {on: func(a args) bool { return a.Action == "list" }, limit: 20, detail: detailSummary, item: threadItem,
		keep: func(it string) bool { return !strings.Contains(it, " [quiet] ") }},
}

// shapeFor parses the shaping arguments of a call to a shapeable tool; nil
// for any other call.
func shapeFor(name string, a args, raw json.RawMessage) (*shaper, error) {
	spec, ok := shapes[name]
	if !ok || spec.on != nil && !spec.on(a) {
		return nil, nil
	}
	sa, err := parseShape(raw)
	if err != nil {
		return nil, err
	}
	if spec.check != nil {
		if err := spec.check(a, sa); err != nil {
			return nil, err
		}
	}
	return &shaper{spec: spec, args: sa}, nil
}

// parseShape reads the shaping arguments from the raw call. fields is a
// list of names or a comma-separated string; an object is fleet_route's
// fields, not these.
func parseShape(raw json.RawMessage) (shapeArgs, error) {
	var r struct {
		Fields json.RawMessage `json:"fields"`
		Limit  *int            `json:"limit"`
		Query  string          `json:"query"`
		Detail string          `json:"detail"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &r); err != nil {
			return shapeArgs{}, fmt.Errorf("bad arguments: %w", err)
		}
	}
	sa := shapeArgs{Limit: r.Limit, Query: strings.TrimSpace(r.Query), Detail: r.Detail}
	switch sa.Detail {
	case "", detailName, detailSummary, detailFull:
	default:
		return sa, fmt.Errorf("detail must be name, summary or full")
	}
	var list []string
	var one string
	switch {
	case json.Unmarshal(r.Fields, &list) == nil:
	case json.Unmarshal(r.Fields, &one) == nil:
		list = strings.Split(one, ",")
	}
	for _, f := range list {
		if f = strings.TrimSpace(f); f != "" {
			sa.Fields = append(sa.Fields, f)
		}
	}
	return sa, nil
}

// shaper shapes one reply.
type shaper struct {
	spec shapeSpec
	args shapeArgs
	// what was left out, for the notes at the end
	cut, matched, items int
}

// limit is the item limit of this call: 0 for none.
func (sh *shaper) limit() int {
	if sh.spec.ownLimit {
		return 0
	}
	return sh.args.limitOr(sh.spec.limit)
}

func (sh *shaper) detail() string { return cmp.Or(sh.args.Detail, sh.spec.detail) }

func (sh *shaper) query() []string {
	if sh.spec.ownQuery {
		return nil
	}
	return sh.args.words()
}

// apply shapes a list reply; a table tool's handler has done its own.
func (sh *shaper) apply(out string) string {
	if sh == nil || sh.spec.table {
		return out
	}
	trail := strings.HasSuffix(out, "\n")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	var res []string
	for i := 0; i < len(lines); {
		whole := sh.rule(lines[i]).whole
		j := i + 1
		for j < len(lines) && (!strings.HasPrefix(lines[j], "## ") || whole && !sh.ownHead(lines[j])) {
			j++
		}
		res = append(res, sh.section(lines[i:j])...)
		i = j
	}
	res = append(res, sh.notes()...)
	text := strings.Join(res, "\n")
	if trail {
		text += "\n"
	}
	return text
}

// part is a header line (item nil) or one item's lines.
type part struct {
	head string
	item []string
}

// rule is how the section that head starts is shaped.
func (sh *shaper) rule(head string) section {
	for p, r := range sh.spec.sections {
		if strings.HasPrefix(head, p) {
			return r
		}
	}
	return section{}
}

// ownHead says whether line is one of the reply's own section headers.
func (sh *shaper) ownHead(line string) bool {
	for p := range sh.spec.sections {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return slices.ContainsFunc(sh.spec.heads, func(p string) bool { return strings.HasPrefix(line, p) })
}

func (sh *shaper) section(lines []string) []string {
	rule := sh.rule(lines[0])
	if rule.whole {
		return lines
	}
	parts := sh.parts(lines)
	show := sh.pick(parts, rule)
	more, first, last := 0, -1, -1
	for i, p := range parts {
		switch {
		case show[i]:
			last = i
			if first < 0 {
				first = i
			}
		case p.item != nil:
			more++
		}
	}
	moreLine := ""
	if more > 0 {
		word := "more"
		if rule.tail {
			word = "older"
		}
		moreLine = fmt.Sprintf("… %d %s (limit=0 for all, or query=WORDS)", more, word)
	}
	var out []string
	for i, p := range parts {
		if moreLine != "" && rule.tail && (i == first || first < 0 && p.item != nil) {
			out, moreLine = append(out, moreLine), ""
		}
		switch {
		case p.item == nil:
			out = append(out, p.head)
		case show[i]:
			out = append(out, sh.render(p.item)...)
		}
		if moreLine != "" && !rule.tail && (i == last || last < 0 && p.item != nil) {
			out, moreLine = append(out, moreLine), ""
		}
	}
	return out
}

// parts splits a section into header lines and items.
func (sh *shaper) parts(lines []string) []part {
	var ps []part
	for _, l := range lines {
		n := len(ps)
		switch {
		case sh.spec.item.MatchString(l):
			ps = append(ps, part{item: []string{l}})
		case n > 0 && ps[n-1].item != nil && l != "" && (l[0] == ' ' || l[0] == '\t'):
			ps[n-1].item = append(ps[n-1].item, l)
		default:
			ps = append(ps, part{head: l})
		}
	}
	return ps
}

// pick is which items show: those that match the query, the first (or, in
// a tail section, the last) limit of them, and every kept one.
func (sh *shaper) pick(parts []part, rule section) map[int]bool {
	words := sh.query()
	var match []int
	for i, p := range parts {
		if p.item == nil {
			continue
		}
		sh.items++
		if matchAll(strings.ToLower(strings.Join(p.item, "\n")), words) {
			match = append(match, i)
		}
	}
	sh.matched += len(match)
	if rule.tail {
		slices.Reverse(match)
	}
	n := sh.limit()
	show := map[int]bool{}
	for k, i := range match {
		if n == 0 || rule.nolimit || k < n || sh.spec.keep != nil && sh.spec.keep(parts[i].item[0]) {
			show[i] = true
		}
	}
	return show
}

func matchAll(text string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// render is one item at this call's detail.
func (sh *shaper) render(item []string) []string {
	switch sh.detail() {
	case detailName:
		return []string{itemName(item[0])}
	case detailSummary:
		out := make([]string, len(item))
		for i, l := range item {
			out[i] = ansi.Truncate(l, summaryWidth, "…")
			if out[i] != l {
				sh.cut++
			}
		}
		return out
	}
	return item
}

// itemName is an item line up to its first ": ", " · " or "] ".
func itemName(l string) string {
	end := len(l)
	for _, sep := range []string{": ", " · ", "] "} {
		if i := strings.Index(l, sep); i >= 0 {
			if sep == "] " {
				i++
			}
			end = min(end, i)
		}
	}
	return l[:end]
}

// notes say what the shaping left out.
func (sh *shaper) notes() []string {
	var out []string
	if q := sh.query(); len(q) > 0 {
		out = append(out, fmt.Sprintf("(query %q: %d of %d items match)", sh.args.Query, sh.matched, sh.items))
	}
	if sh.cut > 0 {
		out = append(out, fmt.Sprintf("(detail=summary: %d lines cut at %d chars; detail=full for the whole text)", sh.cut, summaryWidth))
	}
	return out
}

// statusSummary are fleet_status's columns at detail=summary.
var statusSummary = []string{"name", "team", "status", "progress", "age", "waiting_for", "report"}

// shapeTable shapes fleet_status's table: the columns (fields, else by
// detail), the rows that match the query, at most limit of them but every
// row keep marks; notes say what was left out.
func shapeTable(hdr []string, rows [][]string, sa shapeArgs, limit int, keep func(row []string) bool) (lines, notes []string, err error) {
	cols, err := tableCols(hdr, sa)
	if err != nil {
		return nil, nil, err
	}
	limit = sa.limitOr(limit)
	words := sa.words()
	pickRow := func(r []string) string {
		cells := make([]string, len(cols))
		for i, c := range cols {
			if c < len(r) {
				cells[i] = r[c]
			}
		}
		return strings.Join(cells, " | ")
	}
	lines = append(lines, pickRow(hdr))
	matched, shown := 0, 0
	for _, r := range rows {
		if !matchAll(strings.ToLower(strings.Join(r, " | ")), words) {
			continue
		}
		matched++
		if limit == 0 || shown < limit || keep(r) {
			shown++
			lines = append(lines, pickRow(r))
		}
	}
	if more := matched - shown; more > 0 {
		lines = append(lines, fmt.Sprintf("… %d more (limit=0 for all, or query=WORDS)", more))
	}
	if len(words) > 0 {
		notes = append(notes, fmt.Sprintf("(query %q: %d of %d rows match)", sa.Query, matched, len(rows)))
	}
	if len(sa.Fields) == 0 && sa.Detail == detailSummary && len(cols) < len(hdr) {
		var left []string
		for i, h := range hdr {
			if !slices.Contains(cols, i) {
				left = append(left, h)
			}
		}
		notes = append(notes, "(columns left out: "+strings.Join(left, ", ")+"; detail=full or fields=[…] for them)")
	}
	return lines, notes, nil
}

// tableCols are the indexes of the columns to show.
func tableCols(hdr []string, sa shapeArgs) ([]int, error) {
	var cols []int
	switch {
	case len(sa.Fields) > 0:
		for _, f := range sa.Fields {
			i := slices.Index(hdr, strings.ToLower(f))
			if i < 0 {
				return nil, fmt.Errorf("unknown field %q; fields are: %s", f, strings.Join(hdr, ", "))
			}
			cols = append(cols, i)
		}
	case sa.Detail == detailName:
		cols = []int{0}
	case sa.Detail == detailSummary:
		for i, h := range hdr {
			if slices.Contains(statusSummary, h) {
				cols = append(cols, i)
			}
		}
	default:
		for i := range hdr {
			cols = append(cols, i)
		}
	}
	return cols, nil
}

// shapeProps adds the shaping arguments a shapeable tool lacks to its
// schema; an argument it has already keeps its own description.
func shapeProps(t tool) {
	spec, ok := shapes[t.Name]
	if !ok {
		return
	}
	props, _ := t.InputSchema["properties"].(map[string]any)
	if props == nil {
		return
	}
	pre := ""
	if t.Name == "fleet_thread" {
		pre = "list only: "
	}
	add := func(k string, v map[string]any) {
		if _, has := props[k]; !has {
			props[k] = v
		}
	}
	lim := "at most N items (0: all); the rest are counted in a \"… N more\" line"
	if spec.limit > 0 {
		lim += fmt.Sprintf(" (default %d)", spec.limit)
	}
	add("limit", map[string]any{"type": "integer", "description": pre + lim})
	add("query", str(pre+"only the items containing every word (case-insensitive); headers stay"))
	add("detail", map[string]any{"type": "string", "enum": []string{detailName, detailSummary, detailFull},
		"description": pre + fmt.Sprintf("name: one name per item; summary: lines cut at %d chars; full: the whole text (default %s)", summaryWidth, spec.detail)})
	if spec.table {
		add("fields", map[string]any{"type": "array", "items": map[string]any{"type": "string"},
			"description": "columns to return, e.g. [\"name\",\"status\",\"report\"]; detail=summary is " + strings.Join(statusSummary, ", ")})
	}
}

func init() {
	for _, t := range toolDefs {
		shapeProps(t)
	}
}

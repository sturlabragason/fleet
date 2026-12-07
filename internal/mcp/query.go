package mcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

// fleet_query (ADR-239): a declarative, read-only search over what fleet
// already keeps, so the admiral asks for the rows it needs instead of
// reading whole fleet_status or fleet_reports replies. No code runs: select
// names the sources, where filters rows, fields picks the columns.

var queryToolDef = tool{"fleet_query", "Read-only search, one compact table per source: select agents, reports, notes, todos, threads or tricks (proven techniques: where=task words, repo=DIR); where has free words (all must appear) and field=value, field~substring or since=2h/1d terms; fields picks columns, limit caps rows (default 20). Marks nothing read and changes nothing.", obj([]string{"select"}, map[string]any{
	"select": strList("agents|reports|notes|todos|threads|tricks|cards (a repo's Clara board, where=\"repo=DIR\"), or another registered source; several give one table each (a comma list in one string works too)"),
	"where":  str("e.g. \"status=waiting\", \"agent~cm since=1d\", \"kind=risk pinned=yes\", \"state=blocked key\"; fields: agents name team status profile dir owner report; reports agent state text; notes agent admiral kind pinned text; todos id kind state ctx text"),
	"fields": strList("columns to return, in order (default: each source's main ones)"),
	"limit":  map[string]any{"type": "integer", "description": "rows per source (default 20, max 500), newest first"}})}

const (
	queryLimit    = 20
	queryMaxLimit = 500
	queryCell     = 140 // a cell's cap in runes; reports text gets queryText
	queryText     = 400
	queryReportsN = 1000 // the newest reports searched
)

// qrow is one row of a source: its cells by field and, when it has one,
// the time since= compares.
type qrow struct {
	cells map[string]string
	at    time.Time
}

// querySource is one select= source of fleet_query. A table source sets
// Fields, Defaults and Rows, and fleet_query filters, cuts and renders it;
// a source that only has text lines sets Render and does that itself.
type querySource struct {
	Fields   []string // every field, in table order
	Defaults []string // the columns shown without fields
	Rows     func(s *Server) ([]qrow, error)
	Render   func(s *Server, terms []qterm, limit int) string
}

// querySources is the seam (ADR-239): another file of the package adds a
// source from its own init(), e.g. querySources["tricks"] = querySource{…},
// instead of a new tool.
var querySources = map[string]querySource{
	"agents":  {[]string{"name", "team", "status", "profile", "owner", "age", "dir", "report"}, []string{"name", "team", "status", "profile", "owner", "report"}, queryAgents, nil},
	"reports": {[]string{"time", "agent", "state", "headline", "text"}, []string{"time", "agent", "state", "headline"}, queryReports, nil},
	"notes":   {[]string{"time", "admiral", "agent", "kind", "pinned", "text"}, []string{"time", "agent", "kind", "pinned", "text"}, queryNotes, nil},
	"todos":   {[]string{"id", "kind", "state", "ctx", "age", "text"}, []string{"id", "kind", "state", "ctx", "age", "text"}, queryTodos, nil},
	"threads": {Render: queryThreads},
}

// fleet_query reads the caller's own reports and todos.
func init() { identityBound["fleet_query"] = true }

func querySourceNames() []string { return slices.Sorted(maps.Keys(querySources)) }

// queryArgs is parsed from the raw call: select and fields may each be a
// list or one comma-separated string.
type queryArgs struct {
	Select, Fields flexList
	Where          string
	Limit          int
}

type flexList []string

func (l *flexList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*l = strings.FieldsFunc(one, func(r rune) bool { return r == ',' || r == '|' || r == ' ' })
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("want a string or a list of strings: %w", err)
	}
	*l = many
	return nil
}

// routeFieldsArg is args.Fields: fleet_route's object of changes. Other
// tools pass fields as a list of columns, which it skips so the shared
// args parse doesn't fail; they read their list from the raw call.
type routeFieldsArg map[string]any

func (f *routeFieldsArg) UnmarshalJSON(b []byte) error {
	if t := strings.TrimSpace(string(b)); t == "" || t[0] != '{' {
		return nil
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("fields: %w", err)
	}
	*f = m
	return nil
}

// qterm is one where term: a free word (key ""), key=value, key~substring
// or since=<duration>. raw is the value as written, for a source whose
// value is a path (tricks' repo=DIR).
type qterm struct {
	key, op, val, raw string
	since             time.Duration
}

func parseWhere(where string) ([]qterm, error) {
	var out []qterm
	for w := range strings.FieldsSeq(where) {
		i := strings.IndexAny(w, "=~")
		if i <= 0 {
			out = append(out, qterm{val: strings.ToLower(w)})
			continue
		}
		t := qterm{key: strings.ToLower(w[:i]), op: w[i : i+1], val: strings.ToLower(w[i+1:]), raw: w[i+1:]}
		if t.key == "since" {
			d, err := parseSince(t.val)
			if err != nil {
				return nil, err
			}
			t.since = d
		}
		out = append(out, t)
	}
	return out, nil
}

// parseSince reads 90m, 2h, 1d or 2w.
func parseSince(v string) (time.Duration, error) {
	unit := map[byte]time.Duration{'d': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	if n := len(v); n > 1 && unit[v[n-1]] > 0 {
		if k, err := strconv.ParseFloat(v[:n-1], 64); err == nil && k > 0 {
			return time.Duration(k * float64(unit[v[n-1]])), nil
		}
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("since=%s: want a duration like 90m, 2h, 1d or 2w", v)
	}
	return d, nil
}

// boolWords lets pinned=true and pinned=yes mean the same.
var boolWords = map[string]string{"true": "yes", "1": "yes", "false": "no", "0": "no"}

// match reports whether r passes every term. = matches the whole value or
// its first word ("waiting" matches "waiting (question)").
func (t qterm) match(r qrow, now time.Time) bool {
	switch t.key {
	case "since":
		return !r.at.IsZero() && now.Sub(r.at) <= t.since
	case "":
		for _, c := range r.cells {
			if strings.Contains(strings.ToLower(c), t.val) {
				return true
			}
		}
		return false
	}
	c := strings.ToLower(r.cells[t.key])
	if t.op == "~" {
		return strings.Contains(c, t.val)
	}
	v := t.val
	if b, ok := boolWords[v]; ok {
		v = b
	}
	return c == v || strings.HasPrefix(c, v+" ")
}

func (s *Server) queryCall(_ string, _ args, raw json.RawMessage) (string, error) {
	var q queryArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &q); err != nil {
			return "", fmt.Errorf("fleet_query arguments: %w", err)
		}
	}
	if len(q.Select) == 0 {
		return "", fmt.Errorf("select is required: one or more of %s", strings.Join(querySourceNames(), ", "))
	}
	terms, err := parseWhere(q.Where)
	if err != nil {
		return "", err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = queryLimit
	}
	limit = min(limit, queryMaxLimit)
	var b strings.Builder
	for i, name := range q.Select {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s.querySource(strings.ToLower(name), terms, q.Fields, limit))
	}
	return b.String(), nil
}

// querySource is one source's table, or one line saying why there is none.
func (s *Server) querySource(name string, terms []qterm, fields []string, limit int) string {
	src, ok := querySources[name]
	switch {
	case !ok:
		return fmt.Sprintf("%s: no such source (select %s)\n", name, strings.Join(querySourceNames(), ", "))
	case src.Render != nil:
		return src.Render(s, terms, limit)
	}
	for _, t := range terms {
		if t.key != "" && t.key != "since" && !slices.Contains(src.Fields, t.key) {
			return fmt.Sprintf("%s: no field %q (fields: %s)\n", name, t.key, strings.Join(src.Fields, ", "))
		}
	}
	cols := src.Defaults
	if len(fields) > 0 {
		cols = nil
		for _, f := range fields {
			if f = strings.ToLower(f); slices.Contains(src.Fields, f) {
				cols = append(cols, f)
			}
		}
		if len(cols) == 0 {
			return fmt.Sprintf("%s: none of fields %s (fields: %s)\n", name, strings.Join(fields, ","), strings.Join(src.Fields, ", "))
		}
	}
	rows, err := src.Rows(s)
	if err != nil {
		return fmt.Sprintf("%s: unreadable: %v\n", name, err)
	}
	return renderQuery(name, cols, filterRows(rows, terms, time.Now()), limit)
}

func filterRows(rows []qrow, terms []qterm, now time.Time) []qrow {
	var out []qrow
	for _, r := range rows {
		if !slices.ContainsFunc(terms, func(t qterm) bool { return !t.match(r, now) }) {
			out = append(out, r)
		}
	}
	return out
}

// renderQuery is "name: N" then a " | " table of at most limit rows and
// "… N more" for the rest.
func renderQuery(name string, cols []string, rows []qrow, limit int) string {
	if len(rows) == 0 {
		return name + ": none match\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d\n%s\n", name, len(rows), strings.Join(cols, " | "))
	for _, r := range rows[:min(limit, len(rows))] {
		cells := make([]string, len(cols))
		for i, c := range cols {
			w := queryCell
			if c == "text" {
				w = queryText
			}
			cells[i] = ansi.Truncate(r.cells[c], w, "…")
		}
		b.WriteString(strings.Join(cells, " | ") + "\n")
	}
	if n := len(rows) - limit; n > 0 {
		fmt.Fprintf(&b, "… %d more (raise limit or narrow where)\n", n)
	}
	return b.String()
}

// queryAgents reads the board as fleet_status does, after Refresh.
func queryAgents(s *Server) ([]qrow, error) {
	as, err := s.F.Refresh()
	if err != nil {
		return nil, fmt.Errorf("refresh agents: %w", err)
	}
	teams := s.F.Teams.ByAgent()
	now := time.Now()
	var out []qrow
	for _, a := range as {
		r := qrow{cells: map[string]string{
			"name": a.Name, "team": teams[a.Name].Team, "status": statusWord(a), "profile": a.Profile,
			"owner": a.Owner(), "dir": a.Dir, "report": reportCellAt(a, now),
		}}
		if !a.StatusSince.IsZero() {
			r.cells["age"] = board.Age(now.Sub(a.StatusSince))
		}
		if a.Report != nil {
			r.at = a.Report.At
		}
		out = append(out, r)
	}
	return out, nil
}

// queryReports reads the admiral's newest reports with Inbox all=true, which
// leaves the read marker alone; newest first.
func queryReports(s *Server) ([]qrow, error) {
	ms, err := s.F.Mail().Inbox(s.box(), true, queryReportsN)
	if err != nil {
		return nil, fmt.Errorf("read reports: %w", err)
	}
	out := make([]qrow, 0, len(ms))
	for _, m := range slices.Backward(ms) {
		out = append(out, reportRow(m))
	}
	return out, nil
}

func reportRow(m mail.Msg) qrow {
	st, rest, ok := strings.Cut(m.Text, ": ")
	if !ok || !slices.Contains(mail.ReportStates, st) {
		st, rest = "", m.Text
	}
	head, _, _ := strings.Cut(rest, "\n")
	return qrow{at: m.T, cells: map[string]string{
		"time": m.T.Format("01-02 15:04"), "agent": m.From, "state": st, "headline": head,
		"text": strings.ReplaceAll(rest, "\n", " / "),
	}}
}

// noteKinds are the RAID prefixes fleet_note documents.
var noteKinds = []string{"risk", "assumption", "issue", "decision", "promise", "ask", "request"}

// queryNotes reads decisions.log, newest first; pinned marks the lines also
// in pinned.log.
func queryNotes(s *Server) ([]qrow, error) {
	pinned := map[string]bool{}
	for _, p := range supervisor.Pinned(s.F.Home) {
		pinned[p] = true
	}
	lines := supervisor.TailNotes(s.F.Home, math.MaxInt)
	out := make([]qrow, 0, len(lines))
	for _, l := range slices.Backward(lines) {
		r := noteRow(l)
		r.cells["pinned"] = map[bool]string{true: "yes", false: "no"}[pinned[l]]
		out = append(out, r)
	}
	return out, nil
}

// noteRow splits `2026-11-04T21:40 @admiral [agent] text`.
func noteRow(l string) qrow {
	r := qrow{cells: map[string]string{"admiral": supervisor.Main, "text": l}}
	ts, rest, ok := strings.Cut(l, " ")
	t, err := time.ParseInLocation("2006-01-02T15:04", ts, time.Local)
	if !ok || err != nil {
		return r
	}
	r.at, r.cells["time"] = t, t.Format("01-02 15:04")
	if a, after, ok := strings.Cut(rest, " "); ok && strings.HasPrefix(a, "@") && len(a) > 1 {
		r.cells["admiral"], rest = a[1:], after
	}
	rest = supervisor.CutScope(rest)
	if strings.HasPrefix(rest, "[") {
		if a, after, ok := strings.Cut(rest[1:], "] "); ok {
			r.cells["agent"], rest = a, after
		}
	}
	if k, _, ok := strings.Cut(rest, ":"); ok && slices.Contains(noteKinds, strings.ToLower(k)) {
		r.cells["kind"] = strings.ToLower(k)
	}
	r.cells["text"] = rest
	return r
}

// queryTodos is the admiral's open items and the user's burn-tagged tasks,
// newest first; the store keeps
// only pending ones in reach, so state is always open.
func queryTodos(s *Server) ([]qrow, error) {
	mine, _, ok, err := s.todos()
	switch {
	case err != nil:
		return nil, fmt.Errorf("todo store: %w", err)
	case !ok:
		return nil, fmt.Errorf("no todo store in this build")
	}
	now := time.Now()
	_, tagged := s.tagged(mine)
	mine = append(mine, tagged...)
	slices.SortFunc(mine, func(a, b todo.Item) int { return b.Entry.Compare(a.Entry) })
	out := make([]qrow, 0, len(mine))
	for _, it := range mine {
		out = append(out, qrow{at: it.Entry, cells: map[string]string{
			"id": it.UUID[:min(8, len(it.UUID))], "kind": it.Kind, "state": "open", "ctx": it.Ctx,
			"age": board.Age(now.Sub(it.Entry)), "text": it.Description,
		}})
	}
	return out, nil
}

// threadTool is the thread store's extension tool (ADR-126): fleet_query
// lists through it when a build registers it, never reads it itself.
const threadTool = "fleet_thread"

// queryThreads runs the extension's list action and keeps the lines that
// hold every where word; a key=value term counts its value as a word.
func queryThreads(s *Server, terms []qterm, limit int) string {
	list := args{Action: "list"}
	if _, ok := extTools[threadTool]; !ok {
		return "threads: not in this build\n"
	}
	if err := extGate(s, threadTool, list); err != nil {
		return fmt.Sprintf("threads: %v\n", err)
	}
	out, _, err := extCall(s, threadTool, list)
	if err != nil {
		return fmt.Sprintf("threads: unreadable: %v\n", err)
	}
	var keep []qrow
	for l := range strings.Lines(out) {
		if l = strings.TrimRight(l, "\n"); strings.TrimSpace(l) == "" {
			continue
		}
		low := strings.ToLower(l)
		if !slices.ContainsFunc(terms, func(t qterm) bool { return t.key != "since" && !strings.Contains(low, t.val) }) {
			keep = append(keep, qrow{cells: map[string]string{"line": l}})
		}
	}
	return renderQuery("threads", []string{"line"}, keep, limit)
}

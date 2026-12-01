package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestParseShape(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		fields string
		limit  string
		err    bool
	}{
		{`{}`, "", "nil", false},
		{`{"fields":["name","status"],"limit":0}`, "name,status", "0", false},
		{`{"fields":"name, report"}`, "name,report", "nil", false},
		{`{"fields":{"dir":"/x"}}`, "", "nil", false}, // fleet_route set's fields
		{`{"detail":"huge"}`, "", "nil", true},
	} {
		sa, err := parseShape(json.RawMessage(tc.raw))
		lim := "nil"
		if sa.Limit != nil {
			lim = fmt.Sprint(*sa.Limit)
		}
		if (err != nil) != tc.err || strings.Join(sa.Fields, ",") != tc.fields || lim != tc.limit {
			t.Errorf("%s: fields %q limit %s err %v", tc.raw, sa.Fields, lim, err)
		}
	}
}

// A list reply keeps its headers, cuts items past the limit but never a
// kept one, and says what it cut and how to get it.
func TestShapeList(t *testing.T) {
	thread := "threads: 2 active · 3 quiet\n" +
		"a [active] first goal · a · 0m\n" +
		"b [quiet] second goal · 1h\n" +
		"c [quiet] third goal " + strings.Repeat("x", 200) + "\n" +
		"d [active] fourth goal · 2h\n" +
		"e [quiet] fifth · 3h\n"
	brief := "## Handoff (x)\n" + strings.Repeat("h", 300) + "\n\n" +
		"## Pinned\n(1 older pinned note: fleet_brief file=pinned)\n" +
		"2026-11-01T10:00 rule one\n2026-11-02T10:00 rule two\n2026-11-03T10:00 rule three\n\n" +
		"## Unread reports\n2026-12-01 10:00:00 a: done: x\n2026-12-01 10:01:00 b: blocked: y\nHeadlines only. Call fleet_reports.\n"
	recall := "## notes: 1\n2026-12-01 10:00  report a: " + strings.Repeat("r", 200) + "\n    … the match " + strings.Repeat("m", 200) + "\n"
	for _, tc := range []struct {
		name, tool, args, in string
		want, not            []string
	}{
		{"thread default", "fleet_thread", `{"action":"list","limit":1}`, thread,
			[]string{"threads: 2 active", "a [active]", "d [active]", "… 3 more (limit=0"},
			[]string{"b [quiet]", "c [quiet]", "e [quiet]"}},
		{"thread summary cuts", "fleet_thread", `{"action":"list"}`, thread,
			[]string{"c [quiet] third goal xxx", "…\n", "1 lines cut at 120 chars"}, []string{strings.Repeat("x", 120)}},
		{"thread name", "fleet_thread", `{"action":"list","detail":"name"}`, thread,
			[]string{"\na [active]\nb [quiet]\n"}, []string{"goal"}},
		{"thread query", "fleet_thread", `{"action":"list","query":"FOURTH goal"}`, thread,
			[]string{"threads:", "d [active]", `(query "FOURTH goal": 1 of 5 items match)`}, []string{"a [active]", "b [quiet]"}},
		{"thread other action untouched", "fleet_thread", `{"action":"show","limit":1}`, thread,
			[]string{"e [quiet]", strings.Repeat("x", 200)}, []string{"more"}},
		{"brief tail and whole", "fleet_brief", `{"limit":1}`, brief,
			[]string{strings.Repeat("h", 300), "(1 older pinned note", "… 2 older (limit=0", "rule three", "a: done", "b: blocked", "Headlines only"},
			[]string{"rule one", "rule two"}},
		{"brief handoff heading stays whole", "fleet_brief", `{"limit":1}`,
			"## Handoff (x)\nstate\n## Open questions\n- q1\n- q2\n- q3\n\n## Pinned\n2026-11-01T10:00 rule one\n",
			[]string{"- q1\n- q2\n- q3\n"}, []string{"more (limit"}},
		{"brief file untouched", "fleet_brief", `{"file":"pinned","limit":1}`, brief,
			[]string{"rule one", strings.Repeat("h", 300)}, []string{"older (limit"}},
		{"recall keeps own limit, cuts lines", "fleet_recall", `{"query":"zzz","limit":1}`, recall,
			[]string{"report a: rrr", "    … the match mmm", "2 lines cut"}, []string{"query \"zzz\"", strings.Repeat("r", 150)}},
		{"reports full by default", "fleet_reports", `{"all":true}`, recall,
			[]string{strings.Repeat("r", 200)}, []string{"cut"}},
	} {
		var a args
		_ = json.Unmarshal([]byte(tc.args), &a)
		sh, err := shapeFor(tc.tool, a, json.RawMessage(tc.args))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		out := sh.apply(tc.in)
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: missing %q in:\n%s", tc.name, w, out)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(out, n) {
				t.Errorf("%s: has %q in:\n%s", tc.name, n, out)
			}
		}
	}
}

func TestShapeReportsQueryNeedsAll(t *testing.T) {
	for _, raw := range []string{`{"query":"x"}`, `{"detail":"name"}`, `{"detail":"summary"}`} {
		if _, err := shapeFor("fleet_reports", args{}, json.RawMessage(raw)); err == nil {
			t.Errorf("%s on unread reports would mark unshown text read", raw)
		}
	}
	if _, err := shapeFor("fleet_reports", args{}, json.RawMessage(`{"detail":"full"}`)); err != nil {
		t.Error(err)
	}
}

func TestShapeTable(t *testing.T) {
	hdr := []string{"name", "team", "profile", "status", "report"}
	rows := [][]string{
		{"a1", "t", "p", "working", ""},
		{"a2", "t", "p", "idle", "done: x"},
		{"a3", "", "p", "waiting", "question: which | repo"},
		{"a4", "", "p", "idle", "blocked: y"},
	}
	keep := func(r []string) bool { return r[3] == "waiting" || strings.HasPrefix(r[4], "blocked") }
	n := func(i int) *int { return &i }
	for _, tc := range []struct {
		name string
		sa   shapeArgs
		want string
		err  bool
	}{
		{"full", shapeArgs{}, "name | team | profile | status | report\na1 | t | p | working | \na2 | t | p | idle | done: x\na3 |  | p | waiting | question: which | repo\na4 |  | p | idle | blocked: y", false},
		{"limit keeps waiting and blocked", shapeArgs{Limit: n(1), Detail: detailName}, "name\na1\na3\na4\n… 1 more (limit=0 for all, or query=WORDS)", false},
		{"fields", shapeArgs{Fields: []string{"name", "Report"}, Query: "idle"}, "name | report\na2 | done: x\na4 | blocked: y\n(query \"idle\": 2 of 4 rows match)", false},
		{"summary columns", shapeArgs{Detail: detailSummary, Limit: n(0)}, "name | team | status | report\na1 | t | working | \na2 | t | idle | done: x\na3 |  | waiting | question: which | repo\na4 |  | idle | blocked: y\n(columns left out: profile; detail=full or fields=[…] for them)", false},
		{"unknown field", shapeArgs{Fields: []string{"nope"}}, "", true},
	} {
		lines, notes, err := shapeTable(hdr, rows, tc.sa, 25, keep)
		if (err != nil) != tc.err {
			t.Fatalf("%s: err %v", tc.name, err)
		}
		if got := strings.Join(append(lines, notes...), "\n"); !tc.err && got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
}

// fleet_status takes a fields list while fleet_route set keeps its fields
// object (ADR-239).
func TestShapeFieldsDontClash(t *testing.T) {
	s, _, _ := memServer(t)
	if out, err := s.call("fleet_status", json.RawMessage(`{"fields":["name","status"],"detail":"name"}`)); err != nil {
		t.Fatalf("status with fields: %q %v", out, err)
	}
	if out, err := s.call("fleet_route", json.RawMessage(`{"action":"set","name":"r1","fields":{"dir":"/tmp"}}`)); err != nil {
		t.Fatalf("route set: %q %v", out, err)
	}
	if out, err := s.call("fleet_route", json.RawMessage(`{"action":"show","name":"r1"}`)); err != nil || !strings.Contains(out, "/tmp") {
		t.Fatalf("route show: %q %v", out, err)
	}
}

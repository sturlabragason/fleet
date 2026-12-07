package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseWhereAndMatch(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	row := qrow{at: now.Add(-3 * time.Hour), cells: map[string]string{
		"name": "cm-query", "status": "waiting (question)", "pinned": "yes", "text": "Risk: CI is Slow",
	}}
	for _, tc := range []struct {
		where string
		want  bool
	}{
		{"", true},
		{"status=waiting", true},
		{"status=wait", false},
		{"status~quest", true},
		{"name=CM-QUERY", true},
		{"pinned=true", true},
		{"pinned=no", false},
		{"ci slow", true},
		{"ci fast", false},
		{"since=4h", true},
		{"since=2h", false},
		{"since=1d name~cm", true},
	} {
		terms, err := parseWhere(tc.where)
		if err != nil {
			t.Fatalf("%q: %v", tc.where, err)
		}
		if got := len(filterRows([]qrow{row}, terms, now)) == 1; got != tc.want {
			t.Errorf("where %q matched %v, want %v", tc.where, got, tc.want)
		}
	}
	for _, bad := range []string{"since=soon", "since=-1h", "since=0d"} {
		if _, err := parseWhere(bad); err == nil {
			t.Errorf("parseWhere(%q) took a bad duration", bad)
		}
	}
	if d, _ := parseSince("2w"); d != 14*24*time.Hour {
		t.Errorf("2w = %v", d)
	}
}

func TestNoteRow(t *testing.T) {
	for _, tc := range []struct{ line, admiral, agent, kind, text string }{
		{"2026-11-04T21:40 [a] risk: CI flakes", "main", "a", "risk", "risk: CI flakes"},
		{"2026-11-04T21:40 @print [b] Decision: go", "print", "b", "decision", "Decision: go"},
		{"2026-11-04T21:40 plain note", "main", "", "", "plain note"},
		{"2026-11-04T21:40 @print [topic:gear until:2026-12-05] [b] decision: go", "print", "b", "decision", "decision: go"},
		{"not a timestamp", "main", "", "", "not a timestamp"},
	} {
		r := noteRow(tc.line)
		if r.cells["admiral"] != tc.admiral || r.cells["agent"] != tc.agent || r.cells["kind"] != tc.kind || r.cells["text"] != tc.text {
			t.Errorf("noteRow(%q) = %v", tc.line, r.cells)
		}
	}
}

func queryOf(t *testing.T, s *Server, q map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(q)
	out, err := s.call("fleet_query", raw)
	if err != nil {
		t.Fatalf("fleet_query %v: %v", q, err)
	}
	return out
}

func TestQuerySources(t *testing.T) {
	f := mailHome(t)
	f.Mail().Report("a", "done", "a shipped it\nnext: release")
	f.Mail().Report("b", "blocked", "b needs a key")
	notes := "2026-11-04T21:40 [a] risk: CI flakes\n2026-11-05T09:00 decision: ship\n"
	if err := os.WriteFile(filepath.Join(f.Home, "decisions.log"), []byte(notes), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.Home, "pinned.log"), []byte("2026-11-05T09:00 decision: ship\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(f, nil)
	// A build that registers the thread store extension lists real threads.
	noThreads := "threads: not in this build\n"
	if _, ok := extTools[threadTool]; ok {
		noThreads = ""
	}

	for _, tc := range []struct {
		q        map[string]any
		want     []string
		notWant  []string
		exactOut string
	}{
		// Refresh finds no pane for the board-only agents: gone.
		{q: map[string]any{"select": "agents", "where": "name=a status=gone", "fields": []string{"name", "status"}},
			exactOut: "agents: 1\nname | status\na | gone\n"},
		{q: map[string]any{"select": []string{"reports"}, "where": "agent~a since=1d"},
			want: []string{"reports: 1\n", "| a | done | a shipped it\n"}, notWant: []string{"needs a key"}},
		{q: map[string]any{"select": "reports", "where": "key", "fields": "agent,text"},
			want: []string{"b | b needs a key\n"}},
		{q: map[string]any{"select": "notes", "where": "pinned=yes", "fields": []string{"kind", "text"}},
			exactOut: "notes: 1\nkind | text\ndecision | decision: ship\n"},
		{q: map[string]any{"select": "notes,agents", "where": "kind=risk"},
			want: []string{"notes: 1\n", "risk: CI flakes", "agents: no field \"kind\""}},
		{q: map[string]any{"select": "reports", "limit": 1},
			want: []string{"reports: 2\n", "| b | blocked |", "… 1 more"}, notWant: []string{"shipped"}},
		{q: map[string]any{"select": "threads"}, exactOut: noThreads},
		{q: map[string]any{"select": "todos"}, want: []string{"todos: "}},
		{q: map[string]any{"select": "nope"}, want: []string{"nope: no such source"}},
		{q: map[string]any{"select": "agents", "where": "status=working"}, exactOut: "agents: none match\n"},
	} {
		out := queryOf(t, s, tc.q)
		if tc.exactOut != "" && out != tc.exactOut {
			t.Errorf("%v:\n%q\nwant %q", tc.q, out, tc.exactOut)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: missing %q in\n%s", tc.q, w, out)
			}
		}
		for _, w := range tc.notWant {
			if strings.Contains(out, w) {
				t.Errorf("%v: unexpected %q in\n%s", tc.q, w, out)
			}
		}
	}
	if _, err := s.call("fleet_query", json.RawMessage(`{}`)); err == nil {
		t.Error("fleet_query without select must fail")
	}
	// Read-only: both reports are still unread afterwards.
	if n := len(f.Mail().Peek(s.box())); n != 2 {
		t.Errorf("fleet_query changed the unread reports: %d left, want 2", n)
	}
}

func TestQueryThreadsThroughExtension(t *testing.T) {
	saved, savedTools := exts, extTools
	t.Cleanup(func() { exts, extTools = saved, savedTools })
	exts = append([]Extension{}, exts...)
	extTools = map[string]int{threadTool: len(exts)}
	var got args
	exts = append(exts, Extension{Name: "thread-test", Call: func(_ *Server, _ string, a args) (string, error) {
		got = a
		return "t1 | open | billing migration\nt2 | closed | Billing export\nt3 | open | wiki\n", nil
	}})
	out := queryOf(t, New(mailHome(t), nil), map[string]any{"select": "threads", "where": "billing state=open"})
	if got.Action != "list" || out != "threads: 1\nline\nt1 | open | billing migration\n" {
		t.Errorf("action %q, out %q", got.Action, out)
	}
}

// Another file of the package adds a source from its init() (ADR-239 seam).
func TestQueryRegisteredSource(t *testing.T) {
	querySources["registered-test"] = querySource{Fields: []string{"name", "use"}, Defaults: []string{"name"}, Rows: func(*Server) ([]qrow, error) {
		return []qrow{{cells: map[string]string{"name": "grep", "use": "search"}}, {cells: map[string]string{"name": "jq", "use": "json"}}}, nil
	}}
	t.Cleanup(func() { delete(querySources, "registered-test") })
	if out := queryOf(t, New(mailHome(t), nil), map[string]any{"select": "registered-test", "where": "use=json"}); out != "registered-test: 1\nname\njq\n" {
		t.Errorf("registered source: %q", out)
	}
}

// select=cards reads a repo's Clara board (ADR-310); a filter shows only
// the cards it matches.
func TestQueryCards(t *testing.T) {
	s := New(mailHome(t), nil)
	board, _ := filepath.Abs("../clara/testdata/board")
	out := queryOf(t, s, map[string]any{"select": "cards", "where": "repo=" + board + " ready=yes"})
	if !strings.Contains(out, "DEMO-2") || strings.Contains(out, "DEMO-1 ") {
		t.Errorf("ready cards:\n%s", out)
	}
	if out := queryOf(t, s, map[string]any{"select": "cards"}); !strings.Contains(out, "give the repo") {
		t.Errorf("no repo: %q", out)
	}
}

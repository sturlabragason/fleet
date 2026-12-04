package sidepane

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

func TestTodoRowsGroupProgress(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ts := []taskcli.Task{
		{UUID: "a", Project: "work.d5", Description: "code access", Status: "pending", Urgency: 5, SourceURL: "https://example.com/a"},
		{UUID: "b", Project: "work.d2", Description: "D2 flags", Status: "pending", Urgency: 4, Agent: "a2"},
		{UUID: "c", Project: "work.d5", Description: "reply page", Status: "pending", Priority: "H", Urgency: 9},
		{UUID: "d", Project: "home", Description: "wash", Status: "pending", Urgency: 1},
	}
	draw := func() string { return ansi.Strip(rowsText(todoRowsOf(ts, now, noAgents))) }
	if got := draw(); !strings.Contains(got, "work ░░░░░ 0/3") || !strings.Contains(got, "✦ next reply page") {
		t.Fatalf("before tick:\n%s", got)
	}
	ts[0].Status, ts[0].End = "completed", "20261204T110000Z"
	got := draw()
	for _, want := range []string{"work ██░░░ 1/3", "✓ d5 › code access", "home ░░░░░ 0/1", "1 done today"} {
		if !strings.Contains(got, want) {
			t.Errorf("after tick lacks %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "work") > strings.Index(got, "home") {
		t.Errorf("most urgent project not first:\n%s", got)
	}
	rows := todoRowsOf(ts, now, noAgents)
	var targets []string
	for _, r := range rows {
		if r.Target != "" {
			targets = append(targets, r.Target)
		}
	}
	if !strings.Contains(strings.Join(targets, " "), "url:https://example.com/a") || !strings.Contains(strings.Join(targets, " "), "agent:a2") {
		t.Errorf("targets = %v", targets)
	}
	if !strings.Contains(got, TodoKeysHint) {
		t.Errorf("no keys hint:\n%s", got)
	}
}

func noAgents(string) bool { return false }

func TestTodoLink(t *testing.T) {
	note := func(ds ...string) []taskcli.Annotation {
		as := make([]taskcli.Annotation, len(ds))
		for i, d := range ds {
			as[i].Description = d
		}
		return as
	}
	live := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	sess := note("session: old copilot s-old", "session: w1 claude s-new")
	for _, tc := range []struct {
		name string
		t    taskcli.Task
		live func(string) bool
		want string
	}{
		{"live fleet_agent", taskcli.Task{Agent: "a1", Session: "s1"}, live("a1"), "agent:a1"},
		{"live session agent", taskcli.Task{Annotations: sess}, live("w1"), "agent:w1"},
		{"live spawned agent", taskcli.Task{UUID: "0123456789ab"}, live("todo-01234567"), "agent:todo-01234567"},
		{"fleet_session", taskcli.Task{Agent: "a1", Session: "s1", SourceURL: "https://x.test"}, noAgents, "session:s1"},
		{"latest session", taskcli.Task{Annotations: sess}, noAgents, "session:s-new"},
		{"page", taskcli.Task{Annotations: note("page: reply-d5"), SourceURL: "https://x.test"}, noAgents, "page:reply-d5"},
		{"source_url", taskcli.Task{SourceURL: "https://x.test/a"}, noAgents, "url:https://x.test/a"},
		{"url in a note", taskcli.Task{Annotations: note("see https://x.test/b.")}, noAgents, "url:https://x.test/b"},
		{"gone agent", taskcli.Task{Agent: "a1"}, noAgents, "agent:a1"},
		{"bad values", taskcli.Task{SourceURL: "file:///etc", Annotations: note("page: Bad Name", "session: - - -")}, noAgents, ""},
		{"nothing", taskcli.Task{Description: "wash"}, noAgents, ""},
	} {
		if got := TodoLink(tc.t, tc.live); got != tc.want {
			t.Errorf("%s: TodoLink = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A todo row's keys act on its task: s stops a started one, d and s on a
// done one say so rather than reach the pomodoro, and one with no link is
// NoLink.
func TestTodoRowKeys(t *testing.T) {
	r := todoRow("x", taskcli.Task{UUID: "u1", Status: "pending", Start: "20261204T100000Z"}, noAgents)
	if r.Target != NoLink || r.Keys['s'] != "todo:stop:u1" || r.Keys['d'] != "todo:done:u1" || r.Keys['o'] != NoPage || r.Keys['a'] != "todo:spawn:u1" {
		t.Errorf("open row %+v", r)
	}
	r = todoRow("x", taskcli.Task{UUID: "u2", Status: "completed", SourceURL: "https://x.test"}, noAgents)
	if r.Keys['d'] != Closed || r.Keys['s'] != Closed || r.Keys['o'] != "url:https://x.test" || r.Target != "url:https://x.test" {
		t.Errorf("done row %+v", r)
	}
}

package sidepane

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/timew"
)

// now (a Wednesday) is the public package test's.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTimewBody(t *testing.T) {
	ivs, err := timew.Parse(fixture(t, "timew-week.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := timewBody(ivs, now, 40)
	for _, want := range []string{
		"▶ running acme  10h30m since 01:30",
		"⚠ open 10h30m",
		"Today  11h30m",
		"This week  18h45m",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	// The interval across midnight counts only its own day's part today.
	today := got[strings.Index(got, "Today"):strings.Index(got, "This week")]
	if !strings.Contains(today, "fleet") || !strings.Contains(today, "1h00m") || strings.Contains(today, "review") {
		t.Errorf("today section wrong:\n%s", today)
	}
}

func TestTimewNoTimer(t *testing.T) {
	got := timewBody([]timew.Interval{{Start: now.Add(-time.Hour), End: now, Tags: nil}}, now, 40)
	if !strings.Contains(got, "no timer running") || !strings.Contains(got, "(untagged)") || strings.Contains(got, "⚠") {
		t.Errorf("got\n%s", got)
	}
}

func TestWeekStart(t *testing.T) {
	for _, tc := range []struct{ day, want int }{{30, 30}, {2, 30}, {6, 30}, {7, 7}} {
		m := time.December
		if tc.day == 30 {
			m = time.November
		}
		got := weekStart(time.Date(2026, m, tc.day, 15, 0, 0, 0, time.UTC))
		if got.Day() != tc.want || got.Hour() != 0 || got.Weekday() != time.Monday {
			t.Errorf("weekStart(%d) = %v", tc.day, got)
		}
	}
}

func TestTasksBody(t *testing.T) {
	var raw []taskcli.Task
	if err := json.Unmarshal(fixture(t, "task-export.json"), &raw); err != nil {
		t.Fatal(err)
	}
	got := tasksBody(readTasks(raw), now, 60)
	if !strings.HasPrefix(got, "4 pending · 1 overdue") {
		t.Errorf("head: %q", strings.SplitN(got, "\n", 2)[0])
	}
	order := []string{"acme", "overdue 26/11", "today 15:00", "Follow up", noProject, "Thu 10 Dec"}
	at := 0
	for _, w := range order {
		i := strings.Index(got[at:], w)
		if i < 0 {
			t.Fatalf("%q not after offset %d in\n%s", w, at, got)
		}
		at += i
	}
}

func TestTasksCheckFilter(t *testing.T) {
	for _, tc := range []struct {
		words []string
		ok    bool
	}{
		{[]string{"+tr"}, true},
		{[]string{"+tr", "project:acme", "-done", "due.before:eow"}, true},
		{[]string{"(", "+tr", "or", "+me", ")"}, true},
		{[]string{"+tr", "delete"}, false},
		{[]string{"modify"}, false},
		{[]string{"rc.data.location:/tmp"}, false},
		{[]string{"rc.confirmation:off"}, false},
		{[]string{"+tr;rm"}, false},
		{[]string{"1"}, false},
	} {
		if err := CheckFilter(tc.words); (err == nil) != tc.ok {
			t.Errorf("CheckFilter(%v) = %v, want ok=%v", tc.words, err, tc.ok)
		}
	}
}

func TestProViews(t *testing.T) {
	for _, name := range []string{"timew", "tasks"} {
		if _, err := Lookup(name); err != nil {
			t.Error(err)
		}
	}
	v, _ := Lookup("tasks")
	if err := v.checkFilter([]string{"+tr", "delete"}); err == nil {
		t.Error("tasks took delete")
	}
}

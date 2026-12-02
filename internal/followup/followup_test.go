package followup

import (
	"strings"
	"testing"
	"time"
)

func TestRenderRanksAndCuts(t *testing.T) {
	now := time.Now()
	items := []Item{
		{Key: "a", Area: "fleet", What: "old", Stage: Done, Stuck: "not merged", Next: "merge", Since: now.Add(-3 * time.Hour)},
		{Key: "b", Area: "work", What: "mine", Stage: Requested, Stuck: "no agent on it", Next: "decide", You: true, Since: now.Add(-time.Hour)},
		{Key: "a", Area: "fleet", What: "dup", Stage: Done, Stuck: "not merged", Next: "merge"},
		{Key: "c", Area: "fleet", What: "newest", Stage: Running, Stuck: "stopped", Next: "peek", Since: now.Add(-time.Hour)},
	}
	got := Render(items, now, 2)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	want := []string{"follow-up: 3 stalled, 1 need the user", "- [you] work: mine: requested, no agent on it for 1h; next: decide",
		"- fleet: old: done, not merged for 3h; next: merge", "(1 more, the newest stalls)"}
	if len(lines) != len(want) {
		t.Fatalf("render =\n%s", got)
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d = %q, want prefix %q", i, lines[i], w)
		}
	}
	if Render(nil, now, 5) != "" {
		t.Error("no items should render nothing")
	}
}

// News is what the last pass did not see stuck the same way; an item that
// cleared and stalls again is news again.
func TestNews(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	a := Item{Key: "a", Stuck: "not merged"}
	b := Item{Key: "b", Stuck: "queued"}
	steps := []struct {
		items []Item
		want  string
	}{
		{[]Item{a, b}, "a b"},
		{[]Item{a, b}, ""},
		{[]Item{a, {Key: "b", Stuck: "stopped"}}, "b"},
		{[]Item{a}, ""},
		{[]Item{a, b}, "b"},
	}
	for i, s := range steps {
		news, err := News(home, s.items, now)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, n := range news {
			keys = append(keys, n.Key)
		}
		if got := strings.Join(keys, " "); got != s.want {
			t.Errorf("step %d: news = %q, want %q", i, got, s.want)
		}
	}
	if Due(home, now.Add(time.Minute), time.Hour) || !Due(home, now.Add(time.Hour), time.Hour) {
		t.Error("Due does not follow the last pass")
	}
}

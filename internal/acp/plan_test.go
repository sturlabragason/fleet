package acp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func decodeUpdate(t *testing.T, js string) SessionUpdate {
	t.Helper()
	var u SessionUpdate
	if err := json.Unmarshal([]byte(js), &u); err != nil {
		t.Fatalf("decode %s: %v", js, err)
	}
	return u
}

func TestPlanEntries(t *testing.T) {
	two := []PlanEntry{{Content: "a", Priority: "high", Status: "completed"}, {Content: "b", Priority: "low", Status: "pending"}}
	for _, tc := range []struct {
		name, js string
		id       string
		want     []PlanEntry
		ok       bool
	}{
		{"plan", `{"sessionUpdate":"plan","entries":[{"content":"a","priority":"high","status":"completed"},{"content":"b","priority":"low","status":"pending"}]}`, "", two, true},
		{"items", `{"sessionUpdate":"plan_update","plan":{"type":"items","planId":"p1","entries":[{"content":"a","priority":"high","status":"completed"},{"content":"b","priority":"low","status":"pending"}]}}`, "p1", two, true},
		{"markdown", `{"sessionUpdate":"plan_update","plan":{"type":"markdown","planId":"p2","content":"# Plan\n- [x] a\n- [ ] b\ntext"}}`, "p2",
			[]PlanEntry{{Content: "a", Status: "completed"}, {Content: "b", Status: "pending"}}, true},
		{"bad plan", `{"sessionUpdate":"plan_update","plan":"x"}`, "", nil, false},
		{"not a plan", `{"sessionUpdate":"notice","title":"x","severity":"info"}`, "", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, got, ok := decodeUpdate(t, tc.js).PlanEntries()
			if id != tc.id || ok != tc.ok || !slices.Equal(got, tc.want) {
				t.Fatalf("got %q %v %v, want %q %v %v", id, got, ok, tc.id, tc.want, tc.ok)
			}
		})
	}
}

func TestPlanProgress(t *testing.T) {
	e := func(st ...string) []PlanEntry {
		var out []PlanEntry
		for _, s := range st {
			out = append(out, PlanEntry{Content: "x", Status: s})
		}
		return out
	}
	for _, tc := range []struct {
		in   []PlanEntry
		want string
	}{
		{nil, ""},
		{e("pending", "pending"), "0/2"},
		{e("completed", "in_progress", "pending"), "1/3"},
		{e("completed", "completed"), ""},
	} {
		if got := PlanProgress(tc.in); got != tc.want {
			t.Errorf("PlanProgress(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDiffs(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []DiffStat
	}{
		{"new file", `[{"type":"diff","path":"/a","newText":"1\n2\n3\n"}]`, []DiffStat{{"/a", 3, 0}}},
		{"null old", `[{"type":"diff","path":"/a","oldText":null,"newText":"1"}]`, []DiffStat{{"/a", 1, 0}}},
		{"one line changed", `[{"type":"diff","path":"/a","oldText":"a\nb\nc","newText":"a\nB\nc"}]`, []DiffStat{{"/a", 1, 1}}},
		{"scattered", `[{"type":"diff","path":"/a","oldText":"a\nb\nc\nd\ne","newText":"A\nb\nc\nx\nd\nE"}]`, []DiffStat{{"/a", 3, 2}}},
		{"emptied", `[{"type":"diff","path":"/a","oldText":"a\nb","newText":""}]`, []DiffStat{{"/a", 0, 2}}},
		{"others skipped", `[{"type":"content","content":{"type":"text","text":"x"}},{"type":"terminal","terminalId":"t"},{"type":"diff","path":"/b","oldText":"x","newText":"x"}]`, []DiffStat{{"/b", 0, 0}}},
		{"not a list", `{"type":"text","text":"x"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := SessionUpdate{Kind: UpdateToolCallUpdate, Content: json.RawMessage(tc.content)}
			if got := u.Diffs(); !slices.Equal(got, tc.want) {
				t.Fatalf("Diffs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLineDiffHugeFallsBack(t *testing.T) {
	a := strings.Split(strings.Repeat("a\n", 3000), "\n")
	b := strings.Split(strings.Repeat("b\n", 3000), "\n")
	b[len(b)-1] = "z" // differ at the end, so the tail is not cut
	add, del := lineDiff(a, b)
	if add != len(b) || del != len(a) {
		t.Fatalf("lineDiff = +%d -%d", add, del)
	}
}

func TestCompaction(t *testing.T) {
	for _, tc := range []struct {
		js, id, st, err string
	}{
		{`{"sessionUpdate":"compaction_summary_chunk","compactionId":"c1","content":{"type":"text","text":"s"}}`, "c1", "in_progress", ""},
		{`{"sessionUpdate":"compaction_update","compactionId":"c1","status":"failed","error":"too big"}`, "c1", "failed", "too big"},
		{`{"sessionUpdate":"compaction_update","compactionId":"c2","status":"completed","error":null}`, "c2", "completed", ""},
	} {
		id, st, err := decodeUpdate(t, tc.js).Compaction()
		if id != tc.id || st != tc.st || err != tc.err {
			t.Errorf("%s: got %q %q %q", tc.js, id, st, err)
		}
	}
}

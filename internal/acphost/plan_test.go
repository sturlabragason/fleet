package acphost

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/canvas"
	"github.com/sturlabragason/fleet/internal/status"
)

// planFrames are session/update notifications built by hand from ACP
// schema v1.35 (no real agent was run to capture them).
func planFrames(t *testing.T) []acp.SessionNotification {
	t.Helper()
	f, err := os.Open("testdata/plan_frames.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []acp.SessionNotification
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m struct{ Params acp.SessionNotification }
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("frame %s: %v", sc.Text(), err)
		}
		out = append(out, m.Params)
	}
	return out
}

func planHost(t *testing.T, out io.Writer) *host {
	t.Helper()
	home := t.TempDir()
	tx, err := openTranscript(TranscriptPath(home, "a1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.close() })
	tr := newStubTracker()
	tr.s = trackState{Status: "working"}
	return &host{cfg: Config{Name: "a1", Dir: "/work"}, home: home, tr: tr, tx: tx, out: out,
		state: tr.s, titles: map[string]string{}, subs: map[string]string{}}
}

func TestHostPlanNoticeCompactionDiffs(t *testing.T) {
	for _, replay := range []bool{false, true} {
		t.Run(map[bool]string{false: "live", true: "replay"}[replay], func(t *testing.T) {
			var out strings.Builder
			h := planHost(t, &out)
			h.replaying = replay
			for _, n := range planFrames(t) {
				h.SessionUpdate(n)
			}
			h.mu.Lock()
			h.flush()
			h.mu.Unlock()
			drawn := out.String()
			for _, want := range []string{"plan 1/3 · Draw the plan", "compaction in_progress", "compaction completed",
				"* Edit view.go (in_progress)  internal/view.go +2 −1"} {
				if strings.Count(drawn, want) != 1 {
					t.Errorf("want %q drawn once:\n%s", want, drawn)
				}
			}
			if got := strings.Contains(drawn, "Rate limit"); got == replay {
				t.Errorf("notice drawn=%v on replay=%v:\n%s", got, replay, drawn)
			}
			kinds := map[string]int{}
			for _, e := range Tail(TranscriptPath(h.home, "a1"), 100) {
				kinds[e.Kind]++
			}
			st, ok := status.ReadState(status.StateDir(h.home), "a1")
			if replay {
				if len(kinds) != 0 || ok {
					t.Fatalf("replay recorded %v or wrote state %v", kinds, st)
				}
				return
			}
			want := map[string]int{KindPlan: 1, KindNotice: 1, KindCompaction: 2, KindTool: 2}
			for k, n := range want {
				if kinds[k] != n {
					t.Errorf("%s entries = %d, want %d (%v)", k, kinds[k], n, kinds)
				}
			}
			if !ok || st.Plan != "1/3" || st.Status != "working" {
				t.Fatalf("state = %+v %v, want plan 1/3", st, ok)
			}
		})
	}
}

func TestPlanBook(t *testing.T) {
	items := func(id string, st ...string) acp.SessionUpdate {
		var es []acp.PlanEntry
		for _, s := range st {
			es = append(es, acp.PlanEntry{Content: "x", Status: s})
		}
		b, _ := json.Marshal(acp.PlanContent{Type: "items", PlanID: id, Entries: es})
		return acp.SessionUpdate{Kind: acp.UpdatePlanUpdate, Plan: b}
	}
	removed := func(id string) acp.SessionUpdate { return acp.SessionUpdate{Kind: acp.UpdatePlanRemoved, PlanID: id} }
	var p planBook
	for i, tc := range []struct {
		u       acp.SessionUpdate
		changed bool
		prog    string
	}{
		{items("p1", "pending", "pending"), true, "0/2"},
		{items("p1", "pending", "pending"), false, "0/2"},
		{items("p1", "completed", "pending"), true, "1/2"},
		{items("p2", "pending"), true, "0/1"},
		{removed("p1"), false, "0/1"}, // not the current plan
		{removed("nope"), false, "0/1"},
		{removed("p2"), true, ""},
		{removed("p2"), false, ""},
	} {
		_, changed := p.apply(tc.u)
		if changed != tc.changed || acp.PlanProgress(p.current()) != tc.prog {
			t.Fatalf("step %d: changed %v progress %q, want %v %q", i, changed, acp.PlanProgress(p.current()), tc.changed, tc.prog)
		}
	}
}

func TestViewPlanNoticeCompaction(t *testing.T) {
	plan := func(st ...string) Entry {
		names := []string{"Read the schema", "Draw the plan", "Write tests"}
		e := Entry{Kind: KindPlan}
		for i, s := range st {
			e.Plan = append(e.Plan, acp.PlanEntry{Content: names[i], Status: s})
		}
		return e
	}
	v := newView(io.Discard, nil, colorprofile.TrueColor, "a1", "claude")
	v.add(plan("pending", "pending", "pending"))
	v.add(plan("completed", "in_progress", "pending"))
	v.add(Entry{Kind: KindNotice, Status: "warning", Title: "Rate limit at 80%", Text: "Resets in 2 hours"})
	v.add(Entry{Kind: KindCompaction, ToolID: "c1", Status: "in_progress"})
	v.add(Entry{Kind: KindCompaction, ToolID: "c1", Status: "completed"})
	v.add(Entry{Kind: KindTool, ToolID: "t1", Title: "Edit view.go", Status: "in_progress",
		Diffs: []acp.DiffStat{{Path: "internal/view.go", Add: 2, Del: 1}}})
	v.add(Entry{Kind: KindTool, ToolID: "t1", Status: "completed"})

	for _, tc := range []struct {
		h    int
		want []string
		none []string
	}{
		{12, []string{"plan 1/3 · ▸ Draw the plan", "! Rate limit at 80% · Resets in 2 hours", "✓ context compacted",
			"✓ Edit view.go  internal/view.go +2 −1"}, []string{"compacting", "Write tests"}},
		{20, []string{"plan 1/3", "✓ Read the schema", "▸ Draw the plan", "○ Write tests"}, []string{"· ▸"}},
	} {
		rows := screen(v, 70, tc.h)
		all := strings.Join(rows, "\n")
		for _, w := range tc.want {
			if countIn(rows, w) != 1 {
				t.Errorf("h=%d: want %q once:\n%s", tc.h, w, all)
			}
		}
		for _, w := range tc.none {
			if strings.Contains(all, w) {
				t.Errorf("h=%d: %q drawn:\n%s", tc.h, w, all)
			}
		}
	}

	v.add(plan("completed", "completed", "completed"))
	v.add(plan("completed", "completed", "completed"))
	rows := screen(v, 70, 20)
	if countIn(rows, "plan 1/3") != 0 || countIn(rows, "✓ plan done · 3/3") != 1 {
		t.Fatalf("finished plan not one line:\n%s", strings.Join(rows, "\n"))
	}
}

// An image an agent sends lands on the canvas and the pane shows a
// placeholder (ADR-332); a replayed one is not saved again.
func TestHostImageToCanvas(t *testing.T) {
	for _, replay := range []bool{false, true} {
		var out strings.Builder
		h := planHost(t, &out)
		h.replaying = replay
		h.SessionUpdate(acp.SessionNotification{Update: acp.SessionUpdate{Kind: acp.UpdateAgentMessage,
			Content: json.RawMessage(`{"type":"image","mimeType":"image/png","data":"cG5n","uri":"file:///tmp/shot.png"}`)}})
		items, _ := canvas.List(h.home)
		if got := len(items) == 1 && items[0].Name == "shot.png"; got == replay {
			t.Errorf("replay=%v: canvas = %+v", replay, items)
		}
	}
}

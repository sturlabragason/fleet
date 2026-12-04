package threads

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestTidyPlan(t *testing.T) {
	cfg := Config{}.withDefaults()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	v := View{Focus: "focus", Threads: []Thread{
		{ID: "fresh", State: Quiet, Touched: ago(time.Hour)},
		{ID: "quiet", State: Quiet, Touched: ago(30 * time.Hour), Next: "write the tests"},
		{ID: "live", State: Active, Live: "ag", Touched: ago(30 * time.Hour)},
		{ID: "focus", State: Quiet, Touched: ago(30 * time.Hour)},
		{ID: "paused", State: Paused, stored: Paused, Touched: ago(30 * time.Hour)},
		{ID: "old", State: Paused, stored: Paused, Touched: ago(8 * 24 * time.Hour), Next: "ship it"},
		{ID: "parked", State: Parked, stored: Parked, Touched: ago(30 * 24 * time.Hour)},
		{ID: "gone", State: LetGo, Touched: ago(30 * 24 * time.Hour)},
		{ID: "back", State: Active, stored: Parked, Touched: ago(time.Minute),
			Evidence: []Evidence{{Kind: "report", Ref: "ag"}}},
		// A resurface stamped it an hour ago: not paused again yet.
		{ID: "lifted", State: Quiet, Touched: ago(30 * time.Hour), mark: ago(time.Hour)},
	}}
	got := map[string]record{}
	for _, r := range tidyPlan(v, cfg, now) {
		got[r.ID] = r
	}
	want := map[string]struct {
		state  State
		next   string
		reason string
	}{
		"quiet": {Paused, "write the tests", "auto: paused: no activity for 30h"},
		"old":   {Parked, "ship it", "auto: parked: no activity for 8 days"},
		"back":  {"", "", "auto: resurfaced: new activity (report ag)"},
	}
	for id, w := range want {
		r, ok := got[id]
		if !ok || r.State != w.state || r.Next != w.next || r.Reason != w.reason {
			t.Errorf("%s: %+v, want %+v", id, r, w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("plan touches %d threads, want %d: %+v", len(got), len(want), got)
	}
}

// An auto park waits in the task CLI and reads back with its reason; a hand
// reopen ends the auto note, so show no longer prints it.
func TestTaskwAutoPark(t *testing.T) {
	f := &twFake{}
	twStore(t, f)
	ctx := context.Background()
	s := openStore(home(t, "/nonexistent/proj"))
	must(t, s.putThread(ctx, record{ID: "old", Title: "Old work", State: Parked, Next: "ship it", Reason: "auto: parked: no activity for 8 days"}))
	if c := strings.Join(f.calls, "\n"); !strings.Contains(c, "+parked") || !strings.Contains(c, "wait:someday") {
		t.Errorf("park calls:\n%s", c)
	}
	st, err := s.load(ctx)
	must(t, err)
	if r := st.Threads["old"]; r == nil || r.State != Parked || r.Next != "ship it" || r.Reason != "auto: parked: no activity for 8 days" {
		t.Errorf("load parked: %+v", r)
	}
	must(t, s.putThread(ctx, record{ID: "old", Title: "Old work"}))
	st, err = s.load(ctx)
	must(t, err)
	if r := st.Threads["old"]; r == nil || r.State != "" || r.Reason != "" {
		t.Errorf("load reopened: %+v", r)
	}
}

func TestResurface(t *testing.T) {
	quiet(t, nil, nil)
	ctx := context.Background()
	h := home(t, "/nonexistent/proj")
	must(t, Park(ctx, h, "colour-pick", "ask again on Monday"))
	must(t, Release(ctx, h, "export button", "done elsewhere"))
	must(t, Resurface(ctx, h, "colour-pick", "stalled: CI red"))
	must(t, Resurface(ctx, h, "branch-left", "stalled"))
	v, err := snapshot(ctx, h, now, Config{}, openStore(h), false)
	must(t, err)
	if th, _ := v.Find("colour-pick"); !th.State.Open() || th.State.Resting() || th.Next != "stalled: CI red" || th.Reason != "auto: resurfaced: stalled: CI red" {
		t.Errorf("resurfaced: %s %q %q", th.State, th.Next, th.Reason)
	}
	if th, _ := v.Find("branch-left"); th.State != LetGo || th.Reason != "done elsewhere" {
		t.Errorf("let go must stay let go: %s %q", th.State, th.Reason)
	}
}

// Review fixes: a parked thread whose evidence aged out still shows; a
// hand reopen in the file store keeps its stamp; a task CLI resurface
// does not bring back the pause's next step.
func TestTidyKeepsTrack(t *testing.T) {
	quiet(t, nil, nil)
	ctx := context.Background()
	h := home(t, "/nonexistent/proj")
	s := openStore(h)
	must(t, s.putThread(ctx, record{ID: "aged-out", Title: "Old", State: Parked, At: now.Add(-60 * 24 * time.Hour)}))
	must(t, s.putThread(ctx, record{ID: "reopened", Title: "Back", At: now}))
	v, err := snapshot(ctx, h, now, Config{}, s, false)
	must(t, err)
	if th, ok := v.Find("aged-out"); !ok || th.State != Parked {
		t.Errorf("parked thread left the view: %v %+v", ok, th)
	}
	if st, _ := s.load(ctx); st.Threads["reopened"] == nil {
		t.Error("file store dropped a reopen")
	}

	f := &twFake{}
	twStore(t, f)
	ts := openStore(home(t, "/nonexistent/proj"))
	must(t, ts.putThread(ctx, record{ID: "rt", Title: "R", State: Paused, Next: "write tests", Reason: "auto: paused: no activity for 30h"}))
	must(t, ts.putThread(ctx, record{ID: "rt", Title: "R", Reason: "auto: resurfaced: new activity"}))
	st, err := ts.load(ctx)
	must(t, err)
	if r := st.Threads["rt"]; r == nil || r.State != "" || r.Next != "" || r.Reason != "auto: resurfaced: new activity" {
		t.Errorf("tidy resurface: %+v", r)
	}
	must(t, ts.putThread(ctx, record{ID: "rt", Title: "R", Next: "CI red", Reason: "auto: resurfaced: CI red"}))
	if st, _ := ts.load(ctx); st.Threads["rt"].Next != "CI red" {
		t.Errorf("resurface next: %+v", st.Threads["rt"])
	}
}

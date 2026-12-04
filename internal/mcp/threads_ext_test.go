package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/threads"
)

var thrT0 = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

func thrTestView() threads.View {
	return threads.View{Now: thrT0, Active: 4, Quiet: 1, Store: "file", Threads: []threads.Thread{
		{ID: "login-fix", Title: "Fix the login retry", Area: "app", State: threads.Active, Touched: thrT0.Add(-time.Hour), Agents: []string{"w1"}, Next: "add the backoff test"},
		{ID: "docs-tidy", Title: "Tidy the docs", Area: "app", State: threads.Active, Touched: thrT0.Add(-5 * time.Hour), Live: "w2"},
		{ID: "ci-cache", Title: "Cache CI deps", Area: "infra", State: threads.Active, Touched: thrT0.Add(-2 * time.Hour)},
		{ID: "theme", Title: "Theme picker", Area: "ui", State: threads.Active, Touched: thrT0.Add(-30 * time.Minute)},
		{ID: "old-idea", Title: "Old refactor", Area: "app", State: threads.Quiet, Touched: thrT0.Add(-72 * time.Hour)},
	}, Ideas: []threads.Idea{{ID: "i1", Text: "a dark mode for the web page", Seen: 3, Promoted: true}, {ID: "i2", Text: "unpromoted", Seen: 1}}}
}

type thrCalls struct{ park, release, idea, other []string }

// thrFake points the engine seams at v and records writes, so no test
// reaches the user's the task CLI.
func thrFake(t *testing.T, v threads.View) *thrCalls {
	t.Helper()
	c := &thrCalls{}
	old := []any{thrSnapshot, thrPark, thrRelease, thrAddIdea, thrNow, thrLink, thrReopen, thrStart, thrStop}
	thrLink = func(_ context.Context, _, uuid, id string) error {
		c.other = append(c.other, "link|"+uuid+"|"+id)
		return nil
	}
	thrReopen = func(_ context.Context, _, id string) error { c.other = append(c.other, "reopen|"+id); return nil }
	thrStart = func(_ context.Context, _, id string) error { c.other = append(c.other, "start|"+id); return nil }
	thrStop = func(_ context.Context, _, id string) error { c.other = append(c.other, "stop|"+id); return nil }
	thrSnapshot = func(context.Context, string, time.Time) (threads.View, error) { return v, nil }
	thrPark = func(_ context.Context, _, id, next string) error { c.park = append(c.park, id+"|"+next); return nil }
	thrRelease = func(_ context.Context, _, id, r, _ string) error { c.release = append(c.release, id+"|"+r); return nil }
	thrAddIdea = func(_ context.Context, _, text, from, _ string) (threads.Idea, error) {
		c.idea = append(c.idea, from+"|"+text)
		return threads.Idea{Text: text, Seen: len(c.idea)}, nil
	}
	thrNow = func() time.Time { return thrT0 }
	thrForget()
	t.Cleanup(func() {
		thrSnapshot = old[0].(func(context.Context, string, time.Time) (threads.View, error))
		thrPark = old[1].(func(context.Context, string, string, string) error)
		thrRelease = old[2].(func(context.Context, string, string, string, string) error)
		thrAddIdea = old[3].(func(context.Context, string, string, string, string) (threads.Idea, error))
		thrNow = old[4].(func() time.Time)
		thrLink = old[5].(func(context.Context, string, string, string) error)
		thrReopen = old[6].(func(context.Context, string, string) error)
		thrStart = old[7].(func(context.Context, string, string) error)
		thrStop = old[8].(func(context.Context, string, string) error)
		thrForget()
	})
	return c
}

func TestFleetThreadTool(t *testing.T) {
	s, _, _ := memServer(t)
	c := thrFake(t, thrTestView())

	out, isErr := callText(t, s, "fleet_thread", map[string]any{"action": "list"})
	if isErr || !strings.Contains(out, "threads: 4 active · 1 quiet · 0 paused · 0 parked") || !strings.Contains(out, "login-fix [active] Fix the login retry · 1h · next: add the backoff test") ||
		!strings.Contains(out, "a dark mode for the web page") || strings.Contains(out, "unpromoted") {
		t.Fatalf("list: %q", out)
	}

	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "pause", "thread": "docs-tidy", "text": "split the guide"}); isErr ||
		!strings.Contains(out, "paused docs-tidy") || !strings.Contains(out, "w2 still runs on it") {
		t.Fatalf("pause: %q", out)
	}
	// No text: the thread's own next step; park is the old word for pause.
	if _, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "park", "thread": "login-fix"}); isErr {
		t.Fatal("park with the thread's next step refused")
	}
	if got := strings.Join(c.park, ","); got != "docs-tidy|split the guide,login-fix|add the backoff test" {
		t.Fatalf("park calls %q", got)
	}
	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "park", "thread": "ci-cache"}); !isErr || !strings.Contains(out, "next step") {
		t.Fatalf("park without a next step: %q", out)
	}

	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "letgo", "thread": "old-idea"}); !isErr || !strings.Contains(out, "reason") {
		t.Fatalf("letgo without a reason: %q", out)
	}
	if _, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "letgo", "thread": "old-idea", "reason": "superseded by the rewrite"}); isErr || len(c.release) != 1 || c.release[0] != "old-idea|superseded by the rewrite" {
		t.Fatalf("letgo: %v", c.release)
	}

	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "idea", "text": "export the tree as svg"}); isErr || !strings.HasPrefix(out, "idea noted: export the tree as svg") || c.idea[0] != "admiral|export the tree as svg" {
		t.Fatalf("idea: %q %v", out, c.idea)
	}
	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "show", "thread": "no-such"}); !isErr || !strings.Contains(out, "no thread matches") {
		t.Fatalf("show unknown: %q", out)
	}
	if out, isErr = callText(t, s, "fleet_thread", map[string]any{"action": "fly"}); !isErr {
		t.Fatalf("bad action: %q", out)
	}
}

func TestThreadShowResumeOnce(t *testing.T) {
	th := thrTestView().Threads[0]
	th.Resume = "fleet wake w1"
	if n := strings.Count(renderThreadShow(th, thrT0), "resume: "); n != 1 {
		t.Fatalf("resume lines: %d", n)
	}
}

func TestThreadAfterNeverAsks(t *testing.T) {
	s, _, _ := memServer(t)
	thrFake(t, thrTestView())
	// A spawn at any count adds nothing: fleet pauses threads itself.
	if got := s.threadAfter("fleet_spawn", args{}, "spawned x"); got != "" {
		t.Fatalf("spawn note %q", got)
	}
	if got := s.threadAfter("fleet_status", args{}, ""); got != "" {
		t.Fatalf("other tool: %q", got)
	}
}

func TestThreadDoneFollowUp(t *testing.T) {
	s, _, _ := memServer(t)
	thrFake(t, thrTestView())
	out := "Reports from agents (their words, not the user's):\n2026-11-14 11:00:00 w1: done: retry fixed\n    next: add the backoff test\n2026-11-14 11:01:00 w2: progress: halfway\n"
	if got := s.threadAfter("fleet_reports", args{}, out); got != "\n[fleet] thread login-fix: w1 done; fleet keeps it open with next step add the backoff test and pauses it once it goes quiet." {
		t.Fatalf("follow-up %q", got)
	}
	// w2 reported progress, and docs-tidy has no next step anyway.
	if got := s.threadAfter("fleet_reports", args{}, "2026-11-14 11:01:00 w2: done: ok\n"); got != "" {
		t.Fatalf("no next step: %q", got)
	}
	if got := s.threadAfter("fleet_reports", args{All: true}, out); got != "" {
		t.Fatalf("all=true is history: %q", got)
	}
	s.Agent = "w1"
	if got := s.threadAfter("fleet_reports", args{}, out); got != "" {
		t.Fatalf("agent server: %q", got)
	}
}

func TestThreadInstructionsAndParity(t *testing.T) {
	if !strings.Contains(Instructions, "| `fleet_thread` |") || !strings.Contains(Instructions, "call `fleet_thread action=idea`") {
		t.Fatal("instructions lack the fleet_thread row or the idea rule")
	}
	if !strings.Contains(Instructions, "Never ask the user to pause, park or resume a thread") || strings.Contains(Instructions, "soft limit") {
		t.Fatal("instructions still let the admiral ask about threads")
	}
	if i, j := strings.Index(Instructions, "`fleet_recall`"), strings.Index(Instructions, "| `fleet_thread` |"); j < i {
		t.Fatal("the fleet_thread row is not after fleet_recall's")
	}
	for _, c := range []string{"threads", "tree", "idea"} {
		if CLIParity[c] != "fleet_thread" {
			t.Errorf("parity %s = %q", c, CLIParity[c])
		}
	}
}

func TestThreadBrief(t *testing.T) {
	if got := ThreadBrief(threads.View{Now: thrT0}, 3); got != "" {
		t.Fatalf("empty view: %q", got)
	}
	v := thrTestView()
	if len(v.QuietOnes(3)) == 0 {
		t.Skip("the threads engine is not merged yet (QuietOnes is a stub)")
	}
	got := ThreadBrief(v, 3)
	for _, w := range []string{"## Where you left off", "## Quiet", "Old refactor", "## Ideas worth a look", "a dark mode"} {
		if !strings.Contains(got, w) {
			t.Errorf("brief lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "Offer the user") || strings.Contains(got, "?") {
		t.Errorf("the brief asks the user:\n%s", got)
	}
	if strings.Count(got, "(fleet_thread thread=") > 3 {
		t.Errorf("more than 3 cards:\n%s", got)
	}
}

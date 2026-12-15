package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/todo"
)

// The 2026-12-04 D5 case (ADR-290): the ask for the user's picks on a page
// and the promise to open that page once d5-page3 rebuilt it, while
// d5-page3 was still working on it.
func d5Case(now time.Time) ([]todo.Item, map[string]*board.Agent) {
	main := []todo.Contributor{{Name: "main", Profile: "copilot"}}
	items := []todo.Item{
		{UUID: "fad6a343-2db1", Kind: todo.Ask, Ctx: "business", Entry: now.Add(-time.Minute), Sessions: main,
			Description: "[9e6b9485] D5 4 picks on client-d5-page; when sent, spawn fresh agent for TKT-135 estimate"},
		{UUID: "d4fbbe42-dc45", Kind: todo.Promise, Ctx: "business", Entry: now.Add(-time.Minute), Sessions: main,
			Description: "relay d5-page3 republished client-d5-page (approved brief format + context lines) and open it"},
		{UUID: "20b75c2d-0000", Kind: todo.Ask, Ctx: "business", Entry: now.Add(-time.Hour), Sessions: main,
			Description: "decide whether to send draft-reply.md"},
	}
	agents := map[string]*board.Agent{
		"d5-page3": {Name: "d5-page3", Status: "working", StatusSince: now.Add(-4 * time.Minute),
			Goal: "user 10:29: \"this D5 page doesn't follow the new artifact format\". Page: https://artifacts.example/client-d5-page/ (built by d5-my-part2)",
			Card: &board.Card{Goal: "client-d5-page republished in the approved decision-brief format"}},
	}
	return items, agents
}

func TestWaitsOn(t *testing.T) {
	now := time.Now()
	done := &board.Report{State: "done", At: now}
	asked := &board.Report{State: "question", At: now}
	tests := []struct {
		name  string
		agent *board.Agent
		item  string
		want  bool
	}{
		{"names the agent", &board.Agent{Status: "working"}, "relay web-nav when it merges", true},
		{"shares a page slug with its goal", &board.Agent{Status: "working", Goal: "rebuild https://x/client-d5-page/"}, "picks on client-d5-page", true},
		{"shares a ticket with its goal", &board.Agent{Status: "idle", StatusSince: now, Goal: "estimate TKT-135"}, "send tkt-135 to the client", true},
		{"a plain hyphenated word is not a subject", &board.Agent{Status: "working", Goal: "a decision-brief page"}, "approve the decision-brief format", false},
		{"idle after its done report", &board.Agent{Status: "idle", Report: done, TurnAt: now.Add(-time.Minute)}, "relay web-nav", false},
		{"asking the user itself", &board.Agent{Status: "idle", Report: asked, TurnAt: now.Add(-time.Minute)}, "relay web-nav", false},
		{"parked", &board.Agent{Status: "parked"}, "relay web-nav", false},
		{"idle without a report for an hour", &board.Agent{Status: "idle", StatusSince: now.Add(-time.Hour)}, "relay web-nav", false},
		{"a shared date is not a subject", &board.Agent{Status: "working", Goal: "ship by 2026-12-05"}, "pick a slot on 2026-12-05", false},
		{"unrelated", &board.Agent{Status: "working", Goal: "fix web-nav-2 tests"}, "pick the D2 flags", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.agent.Name = "web-nav"
			it := todo.Item{UUID: "u1", Kind: todo.Ask, Description: tc.item}
			got := waitsOn([]todo.Item{it}, map[string]*board.Agent{"web-nav": tc.agent}, now)["u1"] != ""
			if got != tc.want {
				t.Errorf("waits = %v, want %v", got, tc.want)
			}
		})
	}
}

// The D5 ask waits on d5-page3 through the page it shares with the agent's
// task and with the promise that names it; the unrelated ask still needs
// the user.
func TestOpenItemsBriefD5(t *testing.T) {
	now := time.Now()
	items, agents := d5Case(now)
	waits := waitsOn(items, agents, now)
	out := openItemsBrief(items, waits, nil, now)
	need, rest, _ := strings.Cut(out, "## Waiting on an agent")
	if strings.Contains(need, "fad6a343") || !strings.Contains(need, "[20b75c2d] ask") {
		t.Errorf("needs the user now:\n%s", need)
	}
	for _, id := range []string{"[fad6a343] ask", "[d4fbbe42] promise"} {
		if !strings.Contains(rest, id) {
			t.Errorf("waiting section misses %s:\n%s", id, out)
		}
	}
	if !strings.Contains(rest, "<- d5-page3 (working 4m)") {
		t.Errorf("no agent named:\n%s", out)
	}
	t.Log("\n" + out)

	agents["d5-page3"].Status, agents["d5-page3"].Report = "idle", &board.Report{State: "done", At: now}
	if out := openItemsBrief(items, waitsOn(items, agents, now), nil, now); !strings.Contains(strings.SplitN(out, "## Your other", 2)[0], "fad6a343") {
		t.Errorf("after d5-page3's done the ask needs the user:\n%s", out)
	}
}

func TestFreshHandoff(t *testing.T) {
	now := time.Now()
	items, agents := d5Case(now)
	h := "10:31. the user is on D5.\n\nOpen items:\n" +
		"- [fad6a343] ask (business): D5 4 picks on client-d5-page\n" +
		"- [20b75c2d] ask (business): decide whether to send the draft\n" +
		"- [0330e98a] promise (business): relay taskw-live-panel"
	got := freshHandoff(h, items, waitsOn(items, agents, now))
	for _, want := range []string{
		"client-d5-page (now: waiting on d5-page3 (working 4m), not on the user)",
		"send the draft\n",
		"relay taskw-live-panel (now: closed since the handoff)",
		"10:31. the user is on D5.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// ADR-322, from the 9 Dec brief: days-old asks from other work (a Teams
// restart, two clients' asks) filled "Needs the user now" ahead of the ask an idle
// agent waits on and cut today's request. Today's items and the live
// agent's ask come first; the stale asks are what the 2 KB cap cuts.
func TestOpenItemsBriefTodayFirst(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 30, 0, 0, time.Local)
	ask := func(id, text string, age time.Duration) todo.Item {
		return todo.Item{UUID: id + "-0000", Kind: todo.Ask, Ctx: "business", Entry: now.Add(-age), Description: text}
	}
	items := []todo.Item{
		ask("18bf4f41", "the user restarts Teams after his call, turns off background blur, sets noise suppression Auto/Low", 28*time.Hour),
		ask("2c00e0b4", "merge or bypass PR 5689 (workload team) so k-lb3 can rebuild web-lb-01", 19*time.Hour),
		ask("7f1dd9b6", "the user said 'close it' at 12:11; abandon wiki PR or archive the branch?", 10*time.Minute),
		{UUID: "12e9eb00-0000", Kind: todo.Request, Ctx: "business", Entry: now.Add(-25 * time.Minute), Description: "network artifact for the 13:00 meeting"},
	}
	for i := range 20 {
		items = append(items, ask(fmt.Sprintf("0ld%05d", i), fmt.Sprintf("[c91de2f1] client-r top 5 and client-c urgent messages, item %d of the old pile, padded to brief width", i), 38*time.Hour+time.Duration(i)*time.Minute))
	}
	agents := map[string]*board.Agent{
		"k-lb3": {Name: "k-lb3", Status: "idle", StatusSince: now.Add(-2 * time.Hour), Report: &board.Report{State: "question", At: now.Add(-2 * time.Hour)}},
	}
	waits := waitsOn(items, agents, now)
	out := openItemsBrief(items, waits, liveOn(items, agents, waits), now)
	need, other, _ := strings.Cut(out, "## Your other open items")
	order := []string{"[7f1dd9b6]", "[2c00e0b4]", "[18bf4f41]", "[0ld00000]"}
	for i := 1; i < len(order); i++ {
		if a, b := strings.Index(need, order[i-1]), strings.Index(need, order[i]); a < 0 || b < 0 || a > b {
			t.Errorf("%s not before %s in:\n%s", order[i-1], order[i], out)
		}
	}
	if !strings.Contains(other, "[12e9eb00] request") {
		t.Errorf("today's request cut by older asks:\n%s", out)
	}
	if strings.Contains(out, "[0ld00019]") || !strings.Contains(out, "more not shown") {
		t.Errorf("oldest asks not cut:\n%s", out)
	}
}

// TestHandoffKeepsTimeBoundItem replays the 15 Dec 12:18 handoff (ADR-339):
// the admiral wrote "ask: [ff80090b] …", which filed a fresh copy without
// the original's filing time and close condition; and its prose said the
// user was on a call, which the fresh admiral relayed as current.
func TestHandoffKeepsTimeBoundItem(t *testing.T) {
	for _, tc := range []struct {
		line, id string
	}{
		{"ask: [ff80090b] after call: Sturla signs in to Teams in agent Brave", "ff80090b"},
		{"[ff80090b] after call", "ff80090b"},
		{"promise: relay wave1-lead3 done", ""},
		{"ask: [ADR-12] pick one", ""},
	} {
		id, ok := itemRef(tc.line)
		if !ok {
			ok = refWithKind(tc.line, &id)
		}
		if ok != (tc.id != "") || ok && id != tc.id {
			t.Errorf("%q: id %q, %v; want %q", tc.line, id, ok, tc.id)
		}
	}
	at := time.Date(2026, 12, 15, 12, 18, 0, 0, time.UTC)
	h := "Today's run is blocked on a Teams sign-in while Sturla presents on a call.\nThe archive is done."
	got := markTimeBound(h, at)
	if !strings.Contains(got, `call. ("while sturla presents" was true at 12:18`) || strings.Contains(got, "done. (") {
		t.Errorf("markTimeBound:\n%s", got)
	}
}

package mcp

import (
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
	out := openItemsBrief(items, waits, now)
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
	if out := openItemsBrief(items, waitsOn(items, agents, now), now); !strings.Contains(strings.SplitN(out, "## Your other", 2)[0], "fad6a343") {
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

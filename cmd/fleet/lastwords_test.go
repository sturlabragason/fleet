package main

import (
	"os"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// TestLastWordsReplaysHandoff replays the shape of a real admiral handoff
// (2026-12-09, gen 40, names scrubbed): the user's last asks, the old
// admiral's fleet_admiral handoff, then a message with a screenshot and a
// spawn for it in the seconds before the restart. The handoff note never had
// that message; the fresh admiral got it only as a clipped step line and its
// todo list was empty. After ADR-319 the brief quotes it whole, marked as
// after the handoff, and the todo list holds it.
func TestLastWordsReplaysHandoff(t *testing.T) {
	user := func(m string) string { return `{"type":"user.message","data":{"content":"` + m + `"}}` }
	step := `{"type":"assistant.message","data":{"content":""}}`
	call := func(id, tool, args string) string {
		return `{"type":"tool.execution_start","data":{"toolCallId":"` + id + `","toolName":"` + tool + `","arguments":` + args + `}}`
	}
	done := func(id string) string {
		return `{"type":"tool.execution_complete","data":{"toolCallId":"` + id + `","success":true}}`
	}
	late := "use the boundaries skill on this [image: copilot-image-0984ed.png] the observability lead asked in chat at 11:19 where the log agent runs on the platform and who owns its config, draft me an answer I can paste back to him today"
	f := sessionFleet(t, "0123456789abcdef",
		user("close it"), step,
		user("fan out for this work"), step, call("a", "fleet-fleet_spawn", `{"name":"net-layers","task":"layers"}`), done("a"),
		user("percentage wise how far are we on that mvp"), step,
		user("please open any prs waiting for me, start a leader that can spawn team members"), step,
		call("s", "fleet-fleet_spawn", `{"name":"mvp-lead","task":"drive the board"}`), done("s"),
		call("h", "fleet-fleet_admiral", `{"action":"handoff","summary":"meeting at 13:00; mvp-lead drives the board"}`), done("h"),
		user(late), step,
		call("p", "fleet-fleet_spawn", `{"name":"log-agent","task":"answer the observability lead"}`), done("p"),
	)
	d := withUnanswered(f, supervisor.Main, "0123456789abcdef", draft{Users: -1})
	saveLastWords(f, supervisor.Main, "0123456789abcdef", d)

	if _, ok := supervisor.ReadLastWordsOf(f.Home, supervisor.Main, "a-later-session"); ok {
		t.Error("a later restart that wrote none shows these words")
	}
	words, ok := supervisor.ReadLastWordsOf(f.Home, supervisor.Main, "0123456789abcdef")
	if !ok {
		t.Fatal("no last words saved")
	}
	for _, want := range []string{"> close it", "> " + late + "\n(after the handoff note: not in it)"} {
		if !strings.Contains(words, want) {
			t.Errorf("last words lack %q:\n%s", want, words)
		}
	}
	if strings.Count(words, "after the handoff note: not in it") != 1 {
		t.Errorf("only the message after the handoff is marked:\n%s", words)
	}
	l, _, err := todolist.Read(todolist.AdmiralPath(f.Home, supervisor.Main))
	if err != nil || len(l) != 3 || l[2].Depth != 2 || !strings.Contains(l[2].Text, "use the boundaries skill") {
		t.Fatalf("todo list %v, %v: want the late message as its one task, under Inbox → Inbox (ADR-338)", l, err)
	}

	// The next restart has nothing to say: its brief must not show these.
	saveLastWords(f, supervisor.Main, "0123456789abcdef", draft{})
	if _, ok := supervisor.ReadLastWordsOf(f.Home, supervisor.Main, "0123456789abcdef"); ok {
		t.Error("an older restart's last words survived")
	}
	if _, err := os.Stat(todolist.AdmiralPath(f.Home, supervisor.Main)); err != nil {
		t.Error("the todo list is the admiral's to tick, not fleet's to drop")
	}
}

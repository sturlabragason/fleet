package acphost

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
)

// The admiral's host refuses an answer over the control socket, so no fleet
// tool can approve the admiral's own permission request; a digit typed in
// its pane still answers it (ADR-227).
func TestAdmiralHostAnswersOnlyInThePane(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	r := startRig(t, Config{In: pr, Admiral: true, Prompt: "go"}, acp.AgentCapabilities{})
	r.waitStatus("working")
	got := make(chan string, 1)
	r.conn.turns <- func(h handler) acp.StopReason {
		res, _ := h.RequestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallRef{ToolCallID: "t1", Title: "Run rm"},
			Options:  []acp.PermissionOption{{OptionID: "a", Name: "Allow"}, {OptionID: "r", Name: "Reject"}},
		})
		got <- res.Outcome.OptionID
		return acp.StopEndTurn
	}
	r.waitStatus("waiting")
	for _, req := range []Request{{Op: OpAnswer, Option: 1}, {Op: OpAnswer, OptionID: "a"}} {
		resp, err := r.call(req)
		if err == nil || resp.OK || resp.Err != ErrAdmiralAnswer.Error() {
			t.Fatalf("socket answer %+v = %+v, %v; want refused", req, resp, err)
		}
	}
	if resp, err := r.call(Request{Op: OpState}); err != nil || resp.Question == nil {
		t.Fatalf("question gone after a refused answer: %+v, %v", resp, err)
	}
	fmt.Fprintln(pw, "2")
	if id := <-got; id != "r" {
		t.Fatalf("typed 2 answered %q", id)
	}
	r.waitStatus("idle")
}

// TestAdmiralPaneSteers: a line typed in the admiral's pane mid-turn
// reaches the turn now (ADR-233): fleet_wait takes it while it polls,
// otherwise the turn is steered; Ctrl-Q's hold is the opt-in to wait.
func TestAdmiralPaneSteers(t *testing.T) {
	steered := []string{"cancel", "prompt " + InterruptNote + "fix"}
	cases := []struct {
		name      string
		polling   bool     // fleet_wait polled just before the line
		taken     []string // what the next OpTake returns
		calls     []string // after the first prompt
		heldAfter bool     // the wait stops polling: the held line steers
	}{
		{"no wait: the turn is steered", false, nil, steered, false},
		{"fleet_wait takes it, nothing cancelled", true, []string{"fix"}, nil, false},
		{"a wait that ended: steered after the hold", true, nil, steered, true},
	}
	old := waitHold
	waitHold = 300 * time.Millisecond
	t.Cleanup(func() { waitHold = old })
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer pw.Close()
			r := startRig(t, Config{In: pr, Admiral: true, Prompt: "go"}, acp.AgentCapabilities{})
			r.waitStatus("working")
			if tc.polling {
				if _, err := r.call(Request{Op: OpTake}); err != nil {
					t.Fatal(err)
				}
			}
			before := len(r.conn.Calls())
			fmt.Fprintln(pw, "fix")
			if tc.taken != nil {
				r.waitFor(func() bool {
					resp, err := r.call(Request{Op: OpTake})
					return err == nil && slices.Equal(resp.Queued, tc.taken)
				}, "fleet_wait to take the line")
			}
			if tc.calls != nil {
				r.waitFor(func() bool { return len(r.conn.Calls()) >= before+len(tc.calls) }, "the steer")
			}
			if got := r.conn.Calls()[before:]; !slices.Equal(got, tc.calls) {
				t.Fatalf("calls = %q, want %q", got, tc.calls)
			}
		})
	}
}

// TestPanePromptsGoFirst: held prompts go out with what the user typed in
// the pane ahead of what fleet sent (ADR-233).
func TestPanePromptsGoFirst(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	r := startRig(t, Config{In: pr, Prompt: "go"}, acp.AgentCapabilities{})
	r.waitStatus("working")
	if _, err := r.call(Request{Op: OpPrompt, Text: "[fleet] report"}); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(pw, "mine")
	r.waitFor(func() bool { return strings.Contains(r.out.String(), "mine  (queued") }, "the typed line held")
	r.conn.turns <- func(handler) acp.StopReason { return acp.StopEndTurn }
	want := "prompt mine\n\n[fleet] report"
	r.waitFor(func() bool { return slices.Contains(r.conn.Calls(), want) }, want)
}

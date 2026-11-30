package acphost

import (
	"context"
	"fmt"
	"io"
	"testing"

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

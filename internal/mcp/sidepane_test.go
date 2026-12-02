package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/panels"
)

func TestSidepaneTool(t *testing.T) {
	f := mailHome(t)
	ra, rb := startRPC(t, NewAgent(f, "a")), startRPC(t, NewAgent(f, "b"))
	if msg, isErr := ra.tool("fleet_sidepane", map[string]any{"action": "put", "name": "status", "kind": "kv", "items": []string{"step: \x1b[31mbuild"}}); isErr || !strings.HasPrefix(msg, "panel status is in the side column") {
		t.Fatalf("put: %q", msg)
	}
	if msg, isErr := rb.tool("fleet_sidepane", map[string]any{"action": "put", "name": "bar", "kind": "progress", "value": 3, "max": 4}); isErr {
		t.Fatalf("progress put: %q", msg)
	}
	if msg, isErr := rb.tool("fleet_sidepane", map[string]any{"action": "remove", "name": "bar"}); isErr {
		t.Fatalf("remove own: %q", msg)
	}
	if msg, isErr := rb.tool("fleet_sidepane", map[string]any{"action": "remove", "name": "status"}); !isErr || !strings.Contains(msg, "no panel status of b") {
		t.Fatalf("b removed a's panel: %q", msg)
	}
	if msg, _ := rb.tool("fleet_sidepane", map[string]any{"action": "list"}); !strings.Contains(msg, "a | status | kv | false |") {
		t.Fatalf("list: %q", msg)
	}
	ps, _ := panels.List(f.Home)
	if len(ps) != 1 || ps[0].Items[0] != "step: build" {
		t.Fatalf("stored %+v", ps)
	}

	s := New(f, nil)
	s.Admiral = "main"
	call := func(a map[string]any) (string, error) {
		raw, _ := json.Marshal(a)
		return s.call("fleet_wall", raw)
	}
	if msg, err := call(map[string]any{"action": "panel_put", "name": "plan", "text": "hi"}); err != nil || !strings.Contains(msg, "panel plan") {
		t.Fatalf("admiral put: %q %v", msg, err)
	}
	if msg, err := call(map[string]any{"action": "panel_remove", "name": "status", "owner": "a"}); err != nil || msg != "panel status of a removed" {
		t.Fatalf("admiral remove: %q %v", msg, err)
	}
	if msg, _ := call(map[string]any{"action": "panel_list"}); !strings.Contains(msg, "admiral.main | plan | text") || strings.Contains(msg, "status") {
		t.Fatalf("admiral list: %q", msg)
	}
	ra.tool("fleet_sidepane", map[string]any{"action": "put", "name": "temp", "text": "x"})
	ra.tool("fleet_sidepane", map[string]any{"action": "put", "name": "keep", "text": "x", "pin": true})
	if err := f.Close("a"); err != nil {
		t.Fatal(err)
	}
	if msg, _ := call(map[string]any{"action": "panel_list"}); strings.Contains(msg, "temp") || !strings.Contains(msg, "a | keep | text | true") {
		t.Fatalf("after close: %q", msg)
	}
}

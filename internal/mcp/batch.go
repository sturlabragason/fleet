package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// maxBatchOps caps one fleet_batch call (ADR-239).
const maxBatchOps = 10

var batchToolDef = tool{"fleet_batch", "Run up to 10 read-only fleet tool calls in order and get one reply, a ## header per call, e.g. fleet_brief + fleet_recall + fleet_reports + fleet_status to orient; one call's error does not stop the rest. Writes are refused per call (call them on their own); fleet_reports and fleet_mail action=inbox still mark what they return as read.", obj([]string{"ops"}, map[string]any{
	"ops": map[string]any{"type": "array", "maxItems": maxBatchOps, "description": "the calls, run in order", "items": obj([]string{"tool"}, map[string]any{
		"tool": str("a read-only fleet tool name, e.g. fleet_status; a grouped tool's action goes in args"),
		"args": map[string]any{"type": "object", "description": "that tool's arguments, as you would pass them to it"}})}})}

// batchActions are the read-only tools a batch may run; a non-nil list
// limits the tool's action argument to those values.
var batchActions = map[string][]string{
	"fleet_status": nil, "fleet_info": nil, "fleet_peek": nil, "fleet_brief": nil, "fleet_recall": nil,
	"fleet_sessions": nil, "fleet_profiles": nil, "fleet_changes": nil, "fleet_touching": nil,
	"fleet_reports": nil, "fleet_inbox": nil, "fleet_access": nil, "fleet_admirals": nil,
	"fleet_worktrees": nil, "fleet_branches": nil, "fleet_query": nil, "fleet_help": nil,
	"fleet_checkpoints": nil, "fleet_route": {"", "list", "show"}, "fleet_team": {"list"}, "fleet_adr": {"list"}, "fleet_thread": {"list", "show"},
}

// Registered in init: the handler calls s.call, which reads toolHandlers.
func init() {
	toolHandlers["fleet_batch"] = func(s *Server, _ string, _ args, raw json.RawMessage) (string, error) { return s.batch(raw) }
}

type batchOp struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args"`
}

// batch runs each op through s.call (s.mu is already held by callTool), so
// identityBound, extGate and each tool's own checks apply per op.
func (s *Server) batch(raw json.RawMessage) (string, error) {
	var in struct {
		Ops []batchOp `json:"ops"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("bad arguments: %w", err)
	}
	switch {
	case len(in.Ops) == 0:
		return "", errors.New("ops is required: a list of {tool, args}")
	case len(in.Ops) > maxBatchOps:
		return "", fmt.Errorf("at most %d ops per fleet_batch, got %d", maxBatchOps, len(in.Ops))
	}
	var b strings.Builder
	for i, op := range in.Ops {
		if i > 0 {
			b.WriteString("\n\n")
		}
		out, err := s.batchOne(op)
		if err != nil {
			fmt.Fprintf(&b, "## %s (error)\n%s", op.Tool, err)
			continue
		}
		fmt.Fprintf(&b, "## %s\n%s", op.Tool, strings.TrimRight(out, "\n"))
	}
	return b.String(), nil
}

func (s *Server) batchOne(op batchOp) (string, error) {
	tool, args, err := resolve(op.Tool, op.Args)
	if err != nil {
		return "", err
	}
	op = batchOp{tool, args} // a group's action is judged as its member (ADR-242)
	if err := batchAllowed(op); err != nil {
		return "", err
	}
	return s.call(op.Tool, op.Args)
}

// batchAllowed refuses anything that could change state, so confirmation
// gates never run inside a batch.
func batchAllowed(op batchOp) error {
	actions, ok := batchActions[op.Tool]
	if !ok {
		return fmt.Errorf("not read-only: call %s on its own", op.Tool)
	}
	var a struct {
		Action string `json:"action"`
		Prune  bool   `json:"prune"`
	}
	if len(op.Args) > 0 {
		if err := json.Unmarshal(op.Args, &a); err != nil {
			return fmt.Errorf("bad arguments: %w", err)
		}
	}
	if a.Prune || (actions != nil && !slices.Contains(actions, a.Action)) {
		return fmt.Errorf("not read-only: call %s on its own", op.Tool)
	}
	return nil
}

package mcp

import (
	"encoding/json"
	"strconv"
)

// Turn checkpoint tools (ADR-252), CLI-backed like cliToolDefs: the command
// holds the working check and the text.
var checkpointToolDefs = []tool{
	{"fleet_checkpoints", "An agent's turn checkpoints, newest first: its worktree (uncommitted and untracked files too) saved each time a turn ends, numbered, the last 20 kept. Use before fleet_rollback to pick n.", obj([]string{"name"}, map[string]any{
		"name": str("agent name")})},
	{"fleet_rollback", "Put an agent's worktree back to checkpoint n (default: the one before its current state), e.g. when the user wants an agent's last turn undone. Saves the current state as a checkpoint first and replies with the rollback that undoes it; HEAD and commits stay. Refused while the agent is working unless force=true.", obj([]string{"name"}, map[string]any{
		"name":   str("agent name"),
		"number": map[string]any{"type": "integer", "minimum": 1, "description": "checkpoint number from fleet_checkpoints (default: the previous one)"},
		"force":  map[string]any{"type": "boolean", "description": "roll back even while the agent is working"}})},
}

func init() {
	toolHandlers["fleet_checkpoints"] = checkpointCall
	toolHandlers["fleet_rollback"] = checkpointCall
}

func checkpointCall(s *Server, name string, a args, _ json.RawMessage) (string, error) {
	if err := need(a.Name, "name"); err != nil {
		return "", err
	}
	if err := s.scope(a.Name); err != nil {
		return "", err
	}
	argv := []string{"checkpoints", a.Name}
	if name == "fleet_rollback" {
		argv = []string{"rollback", a.Name}
		if a.Number > 0 {
			argv = append(argv, strconv.Itoa(a.Number))
		}
		if a.Force {
			argv = append(argv, "--force")
		}
	}
	return cliResult(s.runFleet(s.callCtx(), "", argv...))
}

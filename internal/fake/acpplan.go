package fake

import "github.com/sturlabragason/fleet/internal/acp"

// planTurn is the [plan] scenario (ADR-229): a two-step plan, a tool call
// with a diff, a notice and a compaction, then the plan finished.
func (s *server) planTurn(id, call string, pause func() bool) acp.StopReason {
	plan := func(first, second string) acp.SessionUpdate {
		return acp.SessionUpdate{Kind: acp.UpdatePlanUpdate, Plan: raw(acp.PlanContent{Type: "items", PlanID: "p1",
			Entries: []acp.PlanEntry{{Content: "Read notes", Priority: "high", Status: first},
				{Content: "Edit notes", Priority: "medium", Status: second}}})}
	}
	s.update(id, plan("in_progress", "pending"))
	if !pause() {
		return acp.StopCancelled
	}
	s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: call, Title: "Edit notes.md", ToolKind: "edit",
		Status: "completed", Content: raw([]map[string]string{{"type": "diff", "path": "notes.md", "oldText": "a\n", "newText": "a\nb\n"}})})
	s.update(id, acp.SessionUpdate{Kind: acp.UpdateNotice, Severity: "info", Title: "fake notice"})
	s.update(id, acp.SessionUpdate{Kind: acp.UpdateCompaction, CompactionID: "c1", Status: "completed"})
	s.update(id, plan("completed", "completed"))
	return ""
}

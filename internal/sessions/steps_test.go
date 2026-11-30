package sessions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnanswered(t *testing.T) {
	cop := func(typ, content string) string {
		return `{"type":"` + typ + `","data":{"content":` + strings.ReplaceAll(`"`+content+`"`, "\n", `\n`) + `},"timestamp":"2026-11-22T20:41:00Z"}`
	}
	tool := `{"type":"assistant.message","data":{"content":"","toolRequests":[{"name":"fleet-fleet_handoff"}]}}`
	cla := func(typ, content string) string {
		if typ == "assistant" {
			content = `[{"type":"text","text":"` + content + `"}]`
		} else {
			content = `"` + content + `"`
		}
		return `{"type":"` + typ + `","message":{"content":` + content + `}}`
	}
	tests := []struct {
		name   string
		claude bool
		lines  []string
		want   []string
	}{
		{"copilot: queued while the admiral called fleet_handoff", false,
			[]string{cop("user.message", "whats this in dkk?"), cop("assistant.message", "Asking."), tool, cop("user.message", "still waiting for the amounts")},
			[]string{"still waiting for the amounts"}},
		{"copilot: several queued after the last step", false,
			[]string{tool, cop("user.message", "one"), cop("user.message", "two")},
			[]string{"one", "two"}},
		{"copilot: a tool call means the model saw it", false,
			[]string{cop("user.message", "one"), tool}, nil},
		{"copilot: answered", false,
			[]string{cop("user.message", "one"), cop("assistant.message", "Yes.")}, nil},
		{"claude: last prompt unanswered", true,
			[]string{cla("user", "one"), cla("assistant", "Yes."), cla("user", "two"), `{"type":"user","isMeta":true,"message":{"content":"meta"}}`},
			[]string{"two"}},
		{"claude: an interrupt marker is not a message", true,
			[]string{cla("assistant", "Yes."), cla("user", "[Request interrupted by user]")}, nil},
		{"claude: answered", true,
			[]string{cla("user", "one"), cla("assistant", "Yes.")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path, file := dir, filepath.Join(dir, "events.jsonl")
			if tt.claude {
				path, file = filepath.Join(dir, "s.jsonl"), filepath.Join(dir, "s.jsonl")
			}
			if err := os.WriteFile(file, []byte(strings.Join(tt.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := Unanswered(Steps(path)); !slices.Equal(got, tt.want) {
				t.Errorf("Unanswered = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStepsToolCalls(t *testing.T) {
	tests := []struct {
		name   string
		claude bool
		lines  []string
		want   []Step
	}{
		{"copilot: a send returned, a spawn cut off by the restart", false, []string{
			`{"type":"user.message","data":{"content":"give me a plan first"}}`,
			`{"type":"assistant.message","data":{"content":"","toolRequests":[{"name":"fleet-fleet_send"}]}}`,
			`{"type":"tool.execution_start","data":{"toolCallId":"t1","toolName":"fleet-fleet_send","arguments":{"name":"db","text":"urgent: STOP"}}}`,
			`{"type":"tool.execution_complete","data":{"toolCallId":"t1","success":true}}`,
			`{"type":"tool.execution_start","data":{"toolCallId":"t2","toolName":"fleet-fleet_spawn","arguments":{"name":"web","task":"build it"}}}`,
			`{"type":"tool.execution_complete","data":{"toolCallId":"t3","success":false}}`,
			`{"type":"user.message","data":{"content":"and test it"}}`,
		}, []Step{
			{User: "give me a plan first", Seen: true},
			{Tool: "fleet-fleet_send", Target: "db", Text: "urgent: STOP", Done: true, id: "t1"},
			{Tool: "fleet-fleet_spawn", Target: "web", Text: "build it", id: "t2"},
			{User: "and test it"},
		}},
		{"claude: tool_use and a failed tool_result", true, []string{
			`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"u1","name":"mcp__fleet__fleet_send","input":{"name":"db","text":"hi"}}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"u1","is_error":true}]}}`,
			`{"type":"user","message":{"content":"next"}}`,
		}, []Step{
			{Tool: "mcp__fleet__fleet_send", Target: "db", Text: "hi", Done: true, Failed: true, id: "u1"},
			{User: "next"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path, file := dir, filepath.Join(dir, "events.jsonl")
			if tt.claude {
				path, file = filepath.Join(dir, "s.jsonl"), filepath.Join(dir, "s.jsonl")
			}
			if err := os.WriteFile(file, []byte(strings.Join(tt.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := Steps(path); !slices.Equal(got, tt.want) {
				t.Errorf("Steps =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

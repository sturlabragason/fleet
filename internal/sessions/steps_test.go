package sessions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

// TestStepsSkipScreenshots: a pasted screenshot is one multi-megabyte
// session.binary_asset line in a Copilot log (2.7 MB on 2026-12-09); the
// user's messages before it must stay in reach (ADR-319).
func TestStepsSkipScreenshots(t *testing.T) {
	asset := `{"type":"session.binary_asset","data":{"data":"` + strings.Repeat("A", 2<<20) + `"}}`
	tests := []struct {
		name  string
		lines []string
		want  []string
	}{
		{"asset between", []string{`{"type":"user.message","data":{"content":"first"}}`, asset, `{"type":"user.message","data":{"content":"second"}}`}, []string{"first", "second"}},
		{"asset first", []string{asset, `{"type":"user.message","data":{"content":"only"}}`}, []string{"only"}},
		{"asset last", []string{`{"type":"user.message","data":{"content":"only"}}`, asset}, []string{"only"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(tt.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range Steps(dir) {
				got = append(got, s.User)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("user messages %q, want %q", got, tt.want)
			}
		})
	}
}

// TestStepsTimes checks a user message keeps its log time (ADR-339), which
// the admiral's memory compares with an item's filing time.
func TestStepsTimes(t *testing.T) {
	dir := t.TempDir()
	cp := filepath.Join(dir, "copilot")
	if err := os.Mkdir(cp, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := map[string]string{
		filepath.Join(cp, "events.jsonl"): `{"type":"user.message","timestamp":"2026-12-15T11:05:38.951Z","data":{"content":"wave1 status"}}`,
		filepath.Join(dir, "c.jsonl"):     `{"type":"user","timestamp":"2026-12-15T11:05:38.951Z","message":{"content":"wave1 status"}}`,
	}
	want := time.Date(2026, 12, 15, 11, 5, 38, 951e6, time.UTC)
	for p, l := range lines {
		if err := os.WriteFile(p, []byte(l+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{cp, filepath.Join(dir, "c.jsonl")} {
		s := Steps(p)
		if len(s) != 1 || s[0].User != "wave1 status" || !s[0].At.Equal(want) {
			t.Errorf("Steps(%s) = %+v, want one message at %v", p, s, want)
		}
	}
}

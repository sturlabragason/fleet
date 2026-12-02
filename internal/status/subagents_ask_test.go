package status

import (
	"bytes"
	"testing"
)

// TestSubagentAsks replays a real Copilot log (scrubbed) in which a subagent
// asked to run a shell command and was approved (ADR-258).
func TestSubagentAsks(t *testing.T) {
	lines := bytes.SplitAfter(fixture(t, "subagent-permission.jsonl"), []byte("\n"))
	mainAsk := bytes.Replace(lines[3], []byte(`"agentId":"13c8bd21-10dd-42c5-ad87-a876460a8cd0",`), nil, 1)
	now := at("2026-11-02T15:06:00Z")
	for _, c := range []struct {
		name  string
		lines [][]byte
		want  string // Asking's "name|asks", "" for none
	}{
		{"asked", lines[:4], "general-purpose|shell: grep -rn \"mistral\" ~/notes | head -20"},
		{"approved", lines[:5], ""},
		{"finished", lines, ""},
		{"main agent's own ask", append(append([][]byte{}, lines[:3]...), mainAsk), ""},
		{"woken again", append(append([][]byte{}, lines[:4]...), lines[5], []byte(`{"type":"assistant.turn_start","data":{},"agentId":"13c8bd21-10dd-42c5-ad87-a876460a8cd0","timestamp":"2026-11-02T15:06:01Z"}`+"\n")), ""},
	} {
		st, _ := ScanSubagents(bytes.Join(c.lines, nil), Subs{}, now)
		got := ""
		if s := Asking(st.List); s != nil {
			got = s.Name + "|" + s.Asks
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPermRequestText(t *testing.T) {
	for _, c := range []struct {
		p    permRequest
		want string
	}{
		{permRequest{Kind: "shell", Command: "go test\n  ./...", Intention: "Run tests"}, "shell: go test ./..."},
		{permRequest{Kind: "url", URL: "https://example.com", Intention: "Fetch"}, "url: https://example.com"},
		{permRequest{Kind: "mcp", ToolTitle: "fleet_report"}, "mcp: fleet_report"},
		{permRequest{Kind: "read"}, "read"},
		{permRequest{Intention: "Create file"}, "Create file"},
	} {
		if got := c.p.text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
	}
}

package perf

import (
	"strings"
	"testing"
	"time"
)

func cop(typ, ts, data string) string {
	return `{"type":"` + typ + `","timestamp":"` + ts + `","data":` + data + "}\n"
}

func TestReadCopilot(t *testing.T) {
	rules := "# Fleet admiral\n\nReply in 1–3 lines.\n"
	log := cop("session.start", "2026-12-01T10:00:00Z", `{"selectedModel":"claude-opus-5.5"}`) +
		cop("system.message", "2026-12-01T10:00:00Z", `{"content":"You are Copilot.\n<fleet-*>\n`+strings.ReplaceAll(rules, "\n", `\n`)+`\n</fleet-*>\n<tools>"}`) +
		cop("user.message", "2026-12-01T10:00:01Z", `{"content":"start an agent on the parser"}`) +
		cop("assistant.message", "2026-12-01T10:00:03Z", `{"content":"Checking.","toolRequests":[{"name":"fleet-fleet_brief"}]}`) +
		cop("assistant.message", "2026-12-01T10:00:04Z", `{"content":"sub text","agentId":"a1"}`) +
		cop("assistant.message", "2026-12-01T10:00:09Z", `{"content":"","model":"gpt-6","toolRequests":[{"name":"fleet-fleet_spawn"}]}`) +
		cop("assistant.message", "2026-12-01T10:00:12Z", `{"content":"Spawned parser.\n\n- one\n- two\n3. three\nprose line\nparser ▓▓░░ 50%"}`) +
		cop("user.message", "2026-12-01T10:01:00Z", `{"content":"[fleet] report from parser: done"}`) +
		cop("assistant.message", "2026-12-01T10:01:02Z", `{"content":"","toolRequests":[{"name":"fleet-fleet_reports"}]}`) +
		cop("user.message", "2026-12-01T10:02:00Z", `{"content":"thanks"}`) +
		cop("assistant.message", "2026-12-01T10:02:01Z", `{"content":"Done."}`)
	rs, err := ReadCopilot(strings.NewReader(log), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Fatalf("want 2 replies (the wake wrote no text), got %+v", rs)
	}
	a, b := rs[0], rs[1]
	if a.Instr != Hash(rules) || a.Model != "gpt-6" || a.Kind != "user" || a.Session != "s1" {
		t.Errorf("tags: %+v (rules hash %s)", a, Hash(rules))
	}
	if a.Words != 13 || a.Lines != 6 || a.Bullets != 3 || a.Bars != 1 || !a.Over() {
		t.Errorf("shape of the last text: %+v", a)
	}
	if !a.Spawned || a.ToSpawn != 8*time.Second {
		t.Errorf("to spawn %v %v", a.Spawned, a.ToSpawn)
	}
	if b.Model != "claude-opus-5.5" || b.Words != 1 || b.Spawned {
		t.Errorf("second reply falls back to the session model: %+v", b)
	}
}

func TestReadClaude(t *testing.T) {
	log := `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"content":"<command-name>/clear</command-name>"}}
{"type":"user","timestamp":"2026-12-01T10:00:01Z","message":{"content":"[fleet] 2 new reports"}}
{"type":"assistant","timestamp":"2026-12-01T10:00:02Z","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"First."}]}}
{"type":"assistant","timestamp":"2026-12-01T10:00:03Z","isSidechain":true,"message":{"model":"claude-haiku","content":[{"type":"text","text":"side"}]}}
{"type":"assistant","timestamp":"2026-12-01T10:00:05Z","message":{"model":"claude-opus-5-5","content":[{"type":"tool_use","name":"mcp__fleet__fleet_spawn"}]}}
{"type":"user","timestamp":"2026-12-01T10:00:06Z","message":{"content":[{"type":"tool_result","content":"ok"}]}}
{"type":"assistant","timestamp":"2026-12-01T10:00:07Z","message":{"model":"<synthetic>","content":[{"type":"text","text":"Line one.\nLine two.\nLine three.\nLine four."}]}}
{"type":"user","timestamp":"2026-12-01T10:01:00Z","message":{"content":[{"type":"text","text":"pasted ask"}]}}
{"type":"assistant","timestamp":"2026-12-01T10:01:02Z","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"Answer."}]}}
`
	rs, err := ReadClaude(strings.NewReader(log), "k1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[1].Kind != "user" || rs[1].Words != 1 {
		t.Fatalf("want 2 replies, the second for the array-form prompt, got %+v", rs)
	}
	r := rs[0]
	if r.Kind != "wake" || r.Model != "claude-opus-5-5" || r.Instr != "" || r.Lines != 4 || !r.Over() || r.ToSpawn != 4*time.Second {
		t.Errorf("%+v", r)
	}
}

func TestSummarize(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 10, m, 0, 0, time.UTC) }
	rs := []Reply{
		{Session: "a", T: at(5), Instr: "new", Words: 10, Lines: 2, Bullets: 1},
		{Session: "a", T: at(1), Instr: "old", Words: 50, Lines: 5, Bullets: 5, Kind: "user", Spawned: true, ToSpawn: 20 * time.Second},
		{Session: "b", T: at(2), Instr: "old", Words: 30, Lines: 3, Kind: "user", Spawned: true, ToSpawn: 10 * time.Second},
		{Session: "b", T: at(3), Instr: "old", Words: 70, Lines: 4, Bars: 1, Kind: "wake", Spawned: true, ToSpawn: time.Hour},
		{Session: "c", T: at(4), Words: 1, Lines: 1},
	}
	rows := Summarize(rs, Keys["instr"])
	if len(rows) != 3 || rows[0].Key != "old" || rows[1].Key != "-" || rows[2].Key != "new" {
		t.Fatalf("oldest group first: %+v", rows)
	}
	o := rows[0]
	if o.Sessions != 2 || o.Replies != 3 || o.Words != 50 || o.P90Words != 50 || o.Over != 1 || o.BulletShare != 5.0/12 || o.Spawns != 2 || o.ToSpawn != 20*time.Second || !o.From.Equal(at(1)) {
		t.Errorf("old row %+v", o)
	}
	var b strings.Builder
	if err := Write(&b, rows); err != nil || !strings.Contains(b.String(), "OVER 3") || !strings.Contains(b.String(), "33%") {
		t.Errorf("table: %v\n%s", err, b.String())
	}
}

package spend

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestCopilotFixture(t *testing.T) {
	got, ok := NewCache().File("testdata/copilot-events.jsonl", Copilot)
	if !ok {
		t.Fatal("copilot fixture not read")
	}
	want := Spend{Calls: 3, Input: 200, Output: 1000, CacheRead: 55004, CacheWrite: 5000,
		AIC: 12.80125, HasAIC: true, Model: "claude-opus-5", Context: 15, Prompt: 30000}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if got.Total() != 61204 {
		t.Fatalf("total %d", got.Total())
	}
	if s := got.Short(); s != "12.8 AIC" {
		t.Fatalf("short %q", s)
	}
	if l := got.Long(); l != "12.8 AIC (3 calls, 61k tokens, 55k cached)" {
		t.Fatalf("long %q", l)
	}
}

// The fixture has two applied compactions and one failed one, and a subagent
// call whose small context must not count as the agent's. Each compaction's
// own call (11 AIC, 147k tokens) is billed and is never a usage_record, so it
// is added, the failed attempt's too (ADR-79).
func TestCopilotCompactions(t *testing.T) {
	src, err := os.ReadFile("testdata/copilot-compaction.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "events.jsonl")
	lines := bytes.SplitAfter(src, []byte("\n"))
	os.WriteFile(path, bytes.Join(lines[:6], nil), 0o600)
	c := NewCache()
	got, _ := c.File(path, Copilot)
	if got.Compactions != 1 || got.Context != 20 || got.Calls != 3 || got.AIC != 14 {
		t.Fatalf("after first compaction: %+v", got)
	}
	os.WriteFile(path, src, 0o600)
	os.Chtimes(path, timeZero, timeZero)
	got, _ = c.File(path, Copilot)
	if got.Compactions != 2 || got.Context != 9 || got.Calls != 3 || got.Model != "claude-opus-5" ||
		got.Prompt != 18000 || got.CompactedAt != 162000 || got.Refilled() {
		t.Fatalf("got %+v", got)
	}
	if got.AIC != 36 || got.Input != 3*143000+1500 {
		t.Fatalf("compaction calls not counted: %+v", got)
	}
	if s := got.Short(); s != "36.0 AIC ⟲2" {
		t.Fatalf("short %q", s)
	}
	if l := got.Long(); l != "36.0 AIC ⟲2 (3 calls, 646k tokens, 202k cached, compacted 2×)" {
		t.Fatalf("long %q", l)
	}
	var total Spend
	total.Add(got)
	total.Add(got)
	if total.Compactions != 4 || total.Context != 0 {
		t.Fatalf("total %+v", total)
	}
}

// Claude marks a compaction with a compact_boundary system line; an idle one
// (run while the agent waits, before its prompt cache expires) is not the
// full-context churn ADR-71 counts (ADR-79).
func TestClaudeCompactions(t *testing.T) {
	src, err := os.ReadFile("testdata/claude-transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	b := func(uuid, trigger string) string {
		return `{"type":"system","subtype":"compact_boundary","uuid":"` + uuid + `","content":"Conversation compacted","compactMetadata":{"trigger":"` + trigger + `","preTokens":221266}}` + "\n"
	}
	src = append(src, b("c1", "auto")+b("c2", "idle")+b("c3", "manual")...)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(path, src, 0o600)
	got, _ := NewCache().File(path, Claude)
	if got.Compactions != 2 || got.Calls != 2 || got.Output != 340 {
		t.Fatalf("got %+v", got)
	}
}

// A fresh Claude agent read two big files, auto-compacted at 222k and went
// on at 80k: the compaction is real but the context is not full again, so
// it does not count for the recycle hint until it is (ADR-284). Sizes are
// from a real transcript; a sidechain call never sets the context size.
func TestClaudeRefill(t *testing.T) {
	call := func(id string, cached int64, side bool) string {
		return fmt.Sprintf(`{"type":"assistant","isSidechain":%t,"message":{"id":"%s","model":"claude-opus-5-5","usage":{"input_tokens":2,"cache_read_input_tokens":%d,"cache_creation_input_tokens":500,"output_tokens":100}}}`+"\n", side, id, cached)
	}
	boundary := `{"type":"system","subtype":"compact_boundary","uuid":"b1","compactMetadata":{"trigger":"auto","preTokens":222357,"postTokens":22950}}` + "\n"
	path := filepath.Join(t.TempDir(), "s.jsonl")
	c := NewCache()
	for i, step := range []struct {
		add      string
		prompt   int64
		refilled bool
	}{
		{call("m1", 214985, false), 215487, true},
		{boundary, 22950, false},
		{call("m2", 80045, false) + call("m3", 190000, true), 80547, false},
		{call("m4", 178000, false), 178502, true},
	} {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		f.WriteString(step.add)
		f.Close()
		os.Chtimes(path, timeZero, time.Unix(int64(i+1), 0))
		got, _ := c.File(path, Claude)
		if got.Prompt != step.prompt || got.Refilled() != step.refilled {
			t.Fatalf("step %d: prompt %d refilled %v, want %d %v (%+v)", i, got.Prompt, got.Refilled(), step.prompt, step.refilled, got)
		}
	}
}

func TestClaudeFixture(t *testing.T) {
	// Both files hold the same session: a reply split over two content-block
	// lines (one message, counted once), a second reply, and an API error
	// with model <synthetic> that is not a call. One has the running total
	// newer Claude Code keeps; the two must agree.
	want := Spend{Calls: 2, Input: 10, Output: 340, CacheRead: 27000, CacheWrite: 3500,
		Uncredited: 30850, Model: "claude-sonnet-5", Prompt: 15506}
	got, ok := NewCache().File("testdata/claude-transcript.jsonl", Claude)
	if !ok {
		t.Fatal("claude fixture not read")
	}
	if got != want {
		t.Fatalf("with cost-state: got %+v want %+v", got, want)
	}
	old, ok := NewCache().File("testdata/claude-transcript-nocoststate.jsonl", Claude)
	if !ok {
		t.Fatal("older claude fixture not read")
	}
	if old != want {
		t.Fatalf("without cost-state: got %+v want %+v", old, want)
	}
	if s := got.Short(); s != "30k tok" {
		t.Fatalf("short %q", s)
	}
	if l := got.Long(); l != "30k tok (2 calls, 30k tokens, 27k cached)" {
		t.Fatalf("long %q", l)
	}
}

// A duplicate content-block line is still skipped when the two halves land in
// different reads, and a cost-state line keeps overriding the sum.
func TestClaudeIncrementalDedup(t *testing.T) {
	src, err := os.ReadFile("testdata/claude-transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(src, []byte("\n"))
	path := filepath.Join(t.TempDir(), "s.jsonl")
	c := NewCache()
	var written []byte
	for _, l := range lines {
		written = append(written, l...)
		if err := os.WriteFile(path, written, 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, time.Now(), time.Now())
		c.File(path, Claude)
	}
	step, _ := c.File(path, Claude)
	whole, _ := NewCache().File(path, Claude)
	if step != whole {
		t.Fatalf("line by line %+v != whole file %+v", step, whole)
	}
	if step.Calls != 2 {
		t.Fatalf("calls %d", step.Calls)
	}
}

// An ACP agent's transcript carries each turn's usage as agy reports it:
// cached tokens apart from input, thoughts inside output (DESIGN §7b, §7d).
func TestACPTranscript(t *testing.T) {
	got, ok := NewCache().File("testdata/acp-transcript.jsonl", ACP)
	if !ok {
		t.Fatal("acp transcript not read")
	}
	want := Spend{Calls: 2, Input: 26729, Output: 121, CacheRead: 41080, Uncredited: 67930}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if s := got.Short(); s != "67k tok" {
		t.Fatalf("short %q", s)
	}
}

// A Pi session file (captured, content scrubbed): two assistant calls, a
// cache-warming usage entry and a compaction's summary call (ADR-148).
func TestPiSession(t *testing.T) {
	got, ok := NewCache().File("testdata/pi-session.jsonl", Pi)
	if !ok {
		t.Fatal("pi session not read")
	}
	want := Spend{Calls: 2, Input: 2*8194 + 20000, Output: 211 + 384 + 300, CacheRead: 50000, CacheWrite: 100,
		Compactions: 1, Model: "qwen3-agent:4b", Uncredited: 87383}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

// Copilot writes its account's quota now and then on a
// model.model_call_success line that also holds the whole request; the
// latest snapshot wins and survives later usage records.
func TestCopilotQuota(t *testing.T) {
	snap := func(left int, unlimited bool) string {
		u := "false"
		if unlimited {
			u = "true"
		}
		return `{"type":"model.model_call_success","data":{"requestMessages":[{"content":"x"}],"quotaSnapshots":{"chat":{"remainingPercentage":100},"premium_interactions":{"isUnlimitedEntitlement":` + u +
			`,"remainingPercentage":` + strconv.Itoa(left) + `,"resetDate":"2026-12-01T00:00:00Z"}},"provider":"copilot"}}` + "\n"
	}
	usage := `{"type":"session.usage_record","id":"u1","data":{"usage":{"model":"m","inputTokens":10,"outputTokens":1,"maxPromptTokens":100}}}` + "\n"
	tests := []struct {
		name string
		log  string
		want *Quota
	}{
		{"none", usage, nil},
		{"capped", snap(80, false) + snap(62, false) + usage, &Quota{LeftPct: 62, Resets: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}},
		{"unlimited", snap(100, true), &Quota{Unlimited: true, LeftPct: 100, Resets: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(path, []byte(tc.log), 0o600); err != nil {
				t.Fatal(err)
			}
			got, ok := NewCache().File(path, Copilot)
			if !ok {
				t.Fatal("not read")
			}
			if (got.Quota == nil) != (tc.want == nil) || got.Quota != nil && !got.Quota.Resets.Equal(tc.want.Resets) ||
				got.Quota != nil && (got.Quota.LeftPct != tc.want.LeftPct || got.Quota.Unlimited != tc.want.Unlimited) {
				t.Fatalf("quota %+v want %+v", got.Quota, tc.want)
			}
		})
	}
}

// A usage-limit stop (Claude's synthetic usage_limit_reached line) sets
// Limit without counting a call; the next billed call clears it, whether it
// arrives in a later read or the same one (ADR-218).
func TestClaudeLimit(t *testing.T) {
	src, err := os.ReadFile("testdata/claude-limit.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	after := `{"type":"assistant","message":{"id":"msg_b","model":"claude-opus-5-5","usage":{"input_tokens":1,"output_tokens":2}}}` + "\n"
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCache()
	got, _ := c.File(path, Claude)
	if got.Calls != 1 || got.Limit == nil || got.Limit.Kind != "five_hour" || !got.Limit.Until.Equal(time.Unix(1795818600, 0)) {
		t.Fatalf("after the limit: calls %d limit %+v", got.Calls, got.Limit)
	}
	again, _ := c.File(path, Claude) // unchanged file: the limit stays
	if again.Limit == nil {
		t.Fatal("limit lost on a re-read")
	}
	appendFile(t, path, after)
	if got, _ = c.File(path, Claude); got.Calls != 2 || got.Limit != nil {
		t.Fatalf("after a billed call: calls %d limit %+v", got.Calls, got.Limit)
	}
	one := filepath.Join(t.TempDir(), "one.jsonl")
	if err := os.WriteFile(one, append(src, after...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ = NewCache().File(one, Claude); got.Limit != nil {
		t.Fatalf("limit and a later call in one read: limit %+v", got.Limit)
	}
}

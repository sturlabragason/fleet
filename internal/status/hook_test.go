package status

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEventState(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		event string
		want  Status
		ok    bool
	}{
		{"Stop", Idle, true},
		{"stop", Idle, true},
		{"Notification", Waiting, true},
		{"pre-tool-use", Working, true},
		{"UserPromptSubmit", Working, true},
		{"SubagentStop", "", false},
		{"agentStop", Idle, true},
		{"userPromptSubmitted", Working, true},
		{"postToolUseFailure", Working, true},
		{"permissionRequest", "", false},
		{"agent_start", Working, true},
		{"agent_settled", Idle, true},
		{"ui_prompt_start", Waiting, true},
		{"agent_end", "", false},
		{"StopFailure", Error, true},
		{"PostCompact", Idle, true},
		{"ErrorOccurred", Error, true},
		{"CompletelyMadeUp", "", false},
		{"", "", false},
	} {
		s, ok := EventState(c.event, "", now)
		if ok != c.ok || s.Status != c.want {
			t.Errorf("%q: got %q,%v want %q,%v", c.event, s.Status, ok, c.want, c.ok)
		}
	}
}

// TestPayloadAdjust runs a hook's event and stdin JSON the way `fleet hook`
// does: EventState, then what the payload adds.
func TestPayloadAdjust(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		event, in string
		want      Status
		line      string
		ok        bool
	}{
		{"StopFailure", `{"error":"rate_limit","error_details":"429 Too Many Requests","last_assistant_message":"API Error: Rate limit reached"}`,
			Error, "rate_limit: 429 Too Many Requests", true},
		{"StopFailure", `{"error":"server_error"}`, Error, "server_error", true},
		{"PostCompact", `{"trigger":"manual","compact_summary":"..."}`, Idle, "", true},
		{"PostCompact", `{"trigger":"auto"}`, Working, "", true},
		{"ErrorOccurred", `{"error":{"message":"model call failed","name":"Error"},"error_context":"model_call","recoverable":false}`,
			Error, "model call failed", true},
		{"ErrorOccurred", `{"error":{"message":"tool failed","name":"Error"},"error_context":"tool_execution","recoverable":true}`, "", "", false},
		{"Notification", `{"message":"Claude is waiting for your input","notification_type":"idle_prompt"}`, Idle, "", true},
		{"Notification", `{"notification_type":"permission_prompt"}`, Waiting, "permission prompt", true},
		{"PostToolUseFailure", `{"tool_name":"Bash","error":"exit status 1"}`, Working, "", true},
	} {
		s, _ := EventState(c.event, "", now)
		s, ok := ParsePayload([]byte(c.in)).Adjust(c.event, s)
		if ok != c.ok || ok && (s.Status != c.want || s.WaitingFor != c.line) {
			t.Errorf("%s %s: got %q %q %v, want %q %q %v", c.event, c.in, s.Status, s.WaitingFor, ok, c.want, c.line, c.ok)
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "status")
	now := time.Now().Round(time.Millisecond)
	if _, ok := ReadState(dir, "a1"); ok {
		t.Fatal("state before any hook ran")
	}
	s, _ := EventState("notification", "Claude needs your permission to use Bash", now)
	if err := WriteState(dir, "a1", s); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadState(dir, "a1")
	if !ok || got.Status != Waiting || got.WaitingFor != s.WaitingFor || !got.At.Equal(now) {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	// A half-written or broken file must not decide an agent's status.
	os.WriteFile(filepath.Join(dir, "a1.json"), []byte("{not json"), 0o644)
	if _, ok := ReadState(dir, "a1"); ok {
		t.Error("broken state file was trusted")
	}
	WriteState(dir, "a1", s)
	DropState(dir, "a1")
	if _, ok := ReadState(dir, "a1"); ok {
		t.Error("state survived DropState")
	}
}

// Writing a state bumps the directory's mtime: that is the one path the
// watcher has to stat to notice any agent's hook (ADR-49).
func TestWriteStateTouchesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "status")
	s, _ := EventState("stop", "", time.Now())
	if err := WriteState(dir, "a1", s); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := WriteState(dir, "a2", s); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(dir)
	if !after.ModTime().After(before.ModTime()) {
		t.Errorf("dir mtime did not move: %v -> %v", before.ModTime(), after.ModTime())
	}
}

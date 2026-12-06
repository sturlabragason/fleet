package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An older fleet still running (a resident `fleet watch`, say) must not erase
// board keys a newer one wrote: that is how a leader lost its `leader` flag
// seconds after it was spawned, and with it its squad tools (ADR-58).
func TestUnknownKeysSurviveARoundTrip(t *testing.T) {
	dir := t.TempDir()
	raw := `{"agents":{"a1":{"name":"a1","profile":"fake","status":"idle","leader":true,"from_the_future":{"x":1}}}}`
	if err := os.WriteFile(filepath.Join(dir, "board.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewStore(dir)
	if err := s.Update(func(b *Board) error { b.Agents["a1"].Status = "working"; return nil }); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "board.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"from_the_future"`) {
		t.Fatalf("unknown key dropped: %s", b)
	}
	if a := s.Load().Agents["a1"]; !a.Leader || a.Status != "working" {
		t.Fatalf("leader=%v status=%q", a.Leader, a.Status)
	}
}

// A board.json from before the schema key reads as schema 0 with its agents
// intact, and the next write stamps the current schema (ADR-126).
func TestSchemaStampedOnWrite(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "board.json"), []byte(`{"agents":{"a1":{"name":"a1","status":"idle"}}}`), 0o644)
	s := NewStore(dir)
	if b := s.Load(); b.Schema != 0 || b.Agents["a1"] == nil {
		t.Fatalf("old board: schema=%d agents=%v", b.Schema, b.Agents)
	}
	if err := s.Update(func(b *Board) error { b.Agents["a1"].Status = "working"; return nil }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "board.json"))
	if !strings.Contains(string(raw), `"schema": 1`) || s.Load().Schema != Schema {
		t.Fatalf("schema not stamped: %s", raw)
	}
}

// ADR-58 covered only Agent. A newer fleet's key at the top of the board or
// inside a card, check, report, worktree, exit or baseline must survive an
// older one's write too (ADR-62).
func TestUnknownKeysSurviveAtEveryLevel(t *testing.T) {
	dir := t.TempDir()
	raw := `{"writer":{"v":"9"},"agents":{"a1":{"name":"a1","status":"idle",
	"card":{"goal":"g","k_card":1,"checked":{"at":"2026-01-01T00:00:00Z","cmd":"true","want":0,"code":0,"pass":true,"k_check":1}},
	"report":{"state":"done","summary":"s","at":"2026-01-01T00:00:00Z","k_report":1},
	"worktree":{"path":"/p","branch":"b","k_wt":1},
	"exit":{"at":"2026-01-01T00:00:00Z","k_exit":1},
	"baseline":{"head":"h","k_base":1}}}}`
	os.WriteFile(filepath.Join(dir, "board.json"), []byte(raw), 0o644)
	s := NewStore(dir)
	if err := s.Update(func(b *Board) error { b.Agents["a1"].Status = "working"; return nil }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "board.json"))
	for _, k := range []string{"writer", "k_card", "k_check", "k_report", "k_wt", "k_exit", "k_base"} {
		if !strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("%s dropped: %s", k, b)
		}
	}
}

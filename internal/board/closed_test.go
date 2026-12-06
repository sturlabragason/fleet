package board

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Closed records live in closed.json; an update that never asks for them
// neither reads nor writes that file, and a close moves an agent across in
// one update (ADR-113).
func TestClosedLivesInItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	now := time.Now()
	s.Update(func(b *Board) error { b.Agents["w1"] = &Agent{Name: "w1", PaneID: "%1"}; return nil })
	if err := s.Update(func(b *Board) error {
		b.AddClosed(b.Agents["w1"], "t", now)
		delete(b.Agents, "w1")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "board.json")); strings.Contains(string(data), "closed") {
		t.Fatalf("board.json still carries closed records: %s", data)
	}
	if c, ok := s.Load().ClosedRecord("w1", now); !ok || c.Team != "t" || c.Agent.PaneID != "" {
		t.Fatalf("record %+v %v", c, ok)
	}
	// A broken closed.json does not stop updates that don't use it, and
	// stops (without writing) those that do.
	cp := filepath.Join(dir, "closed.json")
	os.WriteFile(cp, []byte("{nope"), 0o644)
	if err := s.Update(func(b *Board) error { b.Agents["a"] = &Agent{Name: "a"}; return nil }); err != nil {
		t.Fatalf("plain update: %v", err)
	}
	if err := s.Update(func(b *Board) error { b.DropClosed("w1"); return nil }); err == nil {
		t.Fatal("update of a broken closed.json succeeded")
	}
	if data, _ := os.ReadFile(cp); string(data) != "{nope" {
		t.Fatalf("closed.json overwritten: %q", data)
	}
}

// A board.json from before ADR-113, or written by an older build still
// running, has its closed records moved to closed.json on the next update,
// the newer of two copies winning.
func TestLegacyClosedMigrates(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	os.WriteFile(filepath.Join(dir, "closed.json"), []byte(`{"x":{"agent":{"name":"x","goal":"old"},"at":"`+now.Add(-time.Hour).Format(time.RFC3339)+`"}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "board.json"), []byte(`{"agents":{},"closed":{"x":{"agent":{"name":"x","goal":"new","peer":"p"},"team":"t","at":"`+now.Format(time.RFC3339)+`"},"y":{"agent":{"name":"y"},"at":"`+now.Format(time.RFC3339)+`"}}}`), 0o644)
	s := NewStore(dir)
	if c, ok := s.Load().ClosedRecord("x", now); !ok || c.Agent.Goal != "new" {
		t.Fatalf("read before migration: %+v", c)
	}
	if err := s.Update(func(*Board) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "board.json")); strings.Contains(string(data), "closed") {
		t.Fatalf("legacy key kept: %s", data)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "closed.json"))
	if !strings.Contains(string(data), `"peer": "p"`) || !strings.Contains(string(data), `"y"`) {
		t.Fatalf("closed.json lost records or keys: %s", data)
	}
	if c, _ := s.Load().ClosedRecord("x", now); c == nil || c.Agent.Goal != "new" || c.Team != "t" {
		t.Fatalf("after migration: %+v", c)
	}
}

func TestPruneClosed(t *testing.T) {
	now := time.Now()
	b := &Board{}
	b.AddClosed(&Agent{Name: "old"}, "", now.Add(-ClosedKeep-time.Minute))
	for i := range ClosedMax + 1 {
		b.AddClosed(&Agent{Name: fmt.Sprintf("a%02d", i), PaneID: "%1"}, "t", now.Add(time.Duration(i)*time.Second))
	}
	set := b.closedSet()
	if len(set) != ClosedMax || set["old"] != nil || set["a00"] != nil || set["a50"] == nil {
		t.Fatalf("kept %d: old=%v a00=%v", len(set), set["old"], set["a00"])
	}
	if set["a50"].Agent.PaneID != "" || set["a50"].Team != "t" {
		t.Errorf("record %+v", set["a50"])
	}
}

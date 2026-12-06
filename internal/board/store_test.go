package board

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUpdateLoad(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.Update(func(b *Board) error { b.Agents["a"] = &Agent{Name: "a", Status: "idle"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if s.Load().Agents["a"].Status != "idle" {
		t.Fatal("not saved")
	}
}

func TestConcurrent(t *testing.T) {
	s := NewStore(t.TempDir())
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.Update(func(b *Board) error { b.Agents[string(rune('a'+i))] = &Agent{}; return nil })
		}(i)
	}
	wg.Wait()
	if n := len(s.Load().Agents); n != 20 {
		t.Fatalf("lost updates: %d", n)
	}
}

func TestBrokenJSON(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "board.json"), []byte("{nope"), 0o644)
	s := NewStore(dir)
	if len(s.Load().Agents) != 0 {
		t.Fatal("want empty")
	}
	if _, err := os.Stat(filepath.Join(dir, "board.json.broken")); err != nil {
		t.Fatal("no backup")
	}
	// A write must not replace the user's state with an empty board (ADR-113).
	err := s.Update(func(b *Board) error { b.Agents["a"] = &Agent{Name: "a"}; return nil })
	if err == nil || !strings.Contains(err.Error(), "does not parse") {
		t.Fatalf("update over a broken board: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "board.json")); string(data) != "{nope" {
		t.Fatalf("board.json overwritten: %q", data)
	}
	if s.Check() == nil {
		t.Error("Check passed a broken board")
	}
}

// The watcher's scrape-only writes are not fsynced; adding an agent and a
// close (board.json and closed.json) are (ADR-113), and so is a new boot
// stamp (ADR-297).
func TestOnlyStructuralWritesSync(t *testing.T) {
	syncs := 0
	orig := writeSync
	writeSync = func(p string, b []byte, m os.FileMode) error { syncs++; return orig(p, b, m) }
	t.Cleanup(func() { writeSync = orig })
	s := NewStore(t.TempDir())
	step := func(name string, want int, fn func(*Board)) {
		t.Helper()
		syncs = 0
		if err := s.Update(func(b *Board) error { fn(b); return nil }); err != nil {
			t.Fatal(err)
		}
		if syncs != want {
			t.Fatalf("%s: %d syncs, want %d", name, syncs, want)
		}
	}
	step("add", 1, func(b *Board) { b.Agents["w1"] = &Agent{Name: "w1"} })
	step("scrape", 0, func(b *Board) { b.Agents["w1"].PaneID = "%2" })
	step("boot stamp", 1, func(b *Board) { b.Agents["w1"].Boot = "boot-1" })
	step("same stamp", 0, func(b *Board) { b.Agents["w1"].LastLine = "x" })
	step("close", 2, func(b *Board) {
		b.AddClosed(b.Agents["w1"], "", time.Now())
		delete(b.Agents, "w1")
	})
}

// An Update that changes nothing leaves board.json alone: the watcher
// refreshes every second, and an idle fleet rewrote the file each time
// (ADR-62).
func TestNoOpUpdateDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	s.Update(func(b *Board) error { b.Agents["a1"] = &Agent{Name: "a1", Status: "idle"}; return nil })
	before, err := os.Stat(filepath.Join(dir, "board.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(b *Board) error { b.Agents["a1"].Status = "idle"; return nil }); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(filepath.Join(dir, "board.json"))
	if !os.SameFile(before, after) {
		t.Fatal("a no-op update replaced board.json")
	}
	s.Update(func(b *Board) error { b.Agents["a1"].Status = "working"; return nil })
	if s.Load().Agents["a1"].Status != "working" {
		t.Fatal("a real change was not written")
	}
}

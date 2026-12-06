package fleet

import (
	"slices"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todo/todotest"
)

// ADR-308: an item whose close condition holds is archived with its
// evidence noted on it; one whose fact is unknown stays open.
func TestTidyItemsClosesOnEvidence(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f := twoAdmirals(t)
	spawnFor(t, f, "", "m1")
	ask, _, err := f.AddItem("main", todo.Ask, "merge once m1 lands", "", "work", "agent:m1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.AddItem("main", todo.Ask, "pick a db", "", "work", "agent:nobody"); err != nil {
		t.Fatal(err)
	}
	tidy := func() []todo.Item {
		t.Helper()
		closeLast.Lock()
		clear(closeLast.at)
		closeLast.Unlock()
		open, err := memTodo.Admiral(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		return f.TidyItems(t.Context(), memTodo, "main", open)
	}
	if got := tidy(); len(got) != 2 {
		t.Fatalf("closed before the fact: %+v", got)
	}
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["m1"].Report = &board.Report{State: "done", Summary: "merged", At: time.Now().Add(time.Second)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := tidy()
	if len(got) != 1 || got[0].Description != "pick a db" {
		t.Fatalf("open after m1 done: %+v", got)
	}
	if ns := memTodo.Notes[ask.UUID]; !slices.Contains(ns, "auto-closed: agent m1 reported done") {
		t.Fatalf("evidence on the task: %q", ns)
	}
}

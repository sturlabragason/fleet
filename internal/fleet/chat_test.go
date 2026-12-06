package fleet

import (
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todo/todotest"
)

// ADR-308 d: an open ask the user typed to the admiral after is listed
// for the handoff with what was said; one with no prompt after is not.
func TestAnsweredInChat(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f := twoAdmirals(t)
	f.UserPrompt("main", "before any ask")
	if _, _, err := f.AddItem("main", todo.Ask, "push agent-hub?", "", "work"); err != nil {
		t.Fatal(err)
	}
	open, _ := memTodo.Admiral(t.Context(), "main")
	if ls := f.AnsweredInChat("main", open); len(ls) != 0 {
		t.Fatalf("no prompt after the ask: %q", ls)
	}
	f.UserPrompt("main", "yes, push it")
	ls := f.AnsweredInChat("main", open)
	if len(ls) != 1 || !strings.Contains(ls[0], `"yes, push it"`) {
		t.Fatalf("answered in chat: %q", ls)
	}
}

package fleet

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// TodoPath is agent name's todo list (ADR-283).
func (f *Fleet) TodoPath(name string) string { return todolist.AgentPath(f.Home, name) }

// seedTodo writes a fresh todo list for a new agent with its goal as the
// first open item and returns the playbook block that names it. A read-only
// agent, which can't write the file, one with no task and one spawned with
// the playbook off get none; a stale list from an earlier agent of that
// name is removed.
func (f *Fleet) seedTodo(name, prompt string, card *board.Card, on bool) string {
	if !on || IsReadOnly(card) || strings.TrimSpace(prompt) == "" {
		f.dropTodo(name)
		return ""
	}
	path := f.TodoPath(name)
	if err := todolist.Seed(path, name, seedGoal(prompt, card)); err != nil {
		logx.For("fleet").Warn("todo list not seeded", "agent", name, "err", err)
		return ""
	}
	return todoBlock(path)
}

// seedGoal is the line seedTodo seeds a list with: the card's goal, else
// the task prompt, on one line.
func seedGoal(prompt string, card *board.Card) string {
	if card != nil && card.Goal != "" {
		return todo.OneLine(card.Goal)
	}
	return todo.OneLine(prompt)
}

// todoBlock is the playbook block that names an agent's todo list.
func todoBlock(path string) string {
	return "## Todo list\n\nYours is `" + path + "`, seeded with your goal. Nest each step under the item it" +
		" belongs to (`- [ ]`, two spaces per level), keep them in the order you work them, append each tweak" +
		" at the end and tick a box (`- [x]`) when it is done. Delete an item you drop."
}

// dropTodo removes agent name's todo list, one an earlier agent of that
// name left.
func (f *Fleet) dropTodo(name string) {
	if err := os.Remove(f.TodoPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		logx.For("fleet").Warn("stale todo list kept", "agent", name, "err", err)
	}
}

// todoOpen is the items of agent a's todo list a done leaves open (the
// seeded goal counts as ticked by the done, #65): nil without a list (an
// agent adopted or spawned before ADR-283) or when it can't be read.
func (f *Fleet) todoOpen(a *board.Agent) todolist.List {
	l, ok, err := todolist.Read(f.TodoPath(a.Name))
	if err != nil {
		logx.For("fleet").Warn("todo list unreadable", "agent", a.Name, "err", err)
	}
	if !ok {
		return nil
	}
	return l.OpenAtDone(seedGoal(a.Goal, a.Card))
}

// todoInfo is fleet_info's todo value: the path, the summary and the list.
func (f *Fleet) todoInfo(name string) string {
	path := f.TodoPath(name)
	l, ok, err := todolist.Read(path)
	switch {
	case err != nil:
		return "unreadable (" + err.Error() + ")"
	case !ok:
		return ""
	case len(l) == 0:
		return path + ": no items"
	}
	return path + ": " + l.Summary() + "\n  " + strings.Join(l.Lines(40), "\n  ")
}

// TodoCell is fleet_status's "(todo N/M)" for agent name, "" without a
// list or with every box ticked.
func (f *Fleet) TodoCell(name string) string {
	l, ok, _ := todolist.Read(f.TodoPath(name))
	open := len(l.Open())
	if !ok || open == 0 {
		return ""
	}
	return fmt.Sprintf(" (todo %d/%d)", open, len(l))
}

// jumpRule is the one exception to working the todo list and queue in
// order, as the worker playbook states it.
const jumpRule = "Only a message that makes your current work wrong, wasted or unsafe, or stops it, lets you" +
	" report done with items open: then add a line \"queue: <why>\"."

// todoText is fleet's reply to a done refused for open todo items.
func todoText(path string, open todolist.List) string {
	var b strings.Builder
	b.WriteString(DoneRefused + "your todo list `" + path + "` still has open items:")
	for _, l := range open.Lines(10) {
		b.WriteString("\n" + strings.TrimLeft(l, " "))
	}
	b.WriteString("\nDo them in order and tick each one (`- [x]`), or delete the ones you dropped, then report done" +
		" again. " + jumpRule)
	return b.String()
}

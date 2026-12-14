package mcp

import (
	"context"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// handoffEntries places the handoff's open items in the admiral's todo
// tree (ADR-319): an item the todo store holds, by its [ref] or its text,
// goes under the area.project the store filed it in; the rest are placed by
// todolist.Add from their words.
func (s *Server) handoffEntries(items []string) []todolist.Entry {
	var open []todo.Item
	if _, err := fleet.TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		open, err = st.Admiral(c, s.Me())
		return err
	}); err != nil {
		open = nil // placed by their words instead
	}
	es := make([]todolist.Entry, 0, len(items))
	for _, raw := range items {
		e := todolist.Entry{Text: raw}
		id, byRef := itemRef(raw)
		_, text := todo.Kind(strings.TrimSpace(raw))
		for _, it := range open {
			if (byRef && strings.HasPrefix(it.UUID, id) || !byRef && it.Description == text) && !strings.HasPrefix(it.Project, "fleet") {
				e.Place = it.Project
				break
			}
		}
		es = append(es, e)
	}
	return es
}

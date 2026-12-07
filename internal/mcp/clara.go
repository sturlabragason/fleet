package mcp

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sturlabragason/fleet/internal/clara"
)

// A repo's Clara board as a fleet_query source (ADR-310): repo=DIR names
// the repo, the other terms filter its cards (status=todo, assignee~agent,
// ready=yes, words in the title), all=yes adds backlog and done.
func init() { querySources["cards"] = querySource{Render: queryCards} }

func queryCards(_ *Server, terms []qterm, limit int) string {
	repo, all := "", false
	var filters []qterm
	for _, t := range terms {
		switch t.key {
		case "repo":
			repo = t.raw
		case "all":
			all = boolWords[t.val] == "yes" || t.val == "yes"
		default:
			filters = append(filters, t)
		}
	}
	if repo == "" {
		return "cards: give the repo, e.g. where=\"repo=/path/to/repo\" (status=todo, ready=yes, assignee~agent, all=yes)\n"
	}
	b, err := clara.Load(repo)
	switch {
	case errors.Is(err, clara.ErrNoBoard):
		return fmt.Sprintf("cards: %s has no Clara board; fleet clara init -C %s sets one up\n", repo, repo)
	case err != nil:
		return fmt.Sprintf("cards: unreadable: %v\n", err)
	}
	now := time.Now()
	b.Cards = slices.DeleteFunc(b.Cards, func(c clara.Card) bool {
		r := qrow{cells: map[string]string{"id": c.ID, "title": c.Title, "status": c.Status, "type": c.Type,
			"priority": c.Priority, "assignee": c.Assignee, "ready": map[bool]string{true: "yes", false: "no"}[c.Ready]}}
		return slices.ContainsFunc(filters, func(t qterm) bool { return !t.match(r, now) })
	})
	if len(filters) > 0 {
		all = true // a filter asked for these cards; don't hide backlog or done ones it matched
	}
	return "cards:\n" + clara.Render(b, all, limit)
}

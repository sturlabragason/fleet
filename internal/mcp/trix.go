package mcp

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/trix"
)

// tricksMax caps the tricks fleet_query returns: a short list to choose
// from at the plan stage, not the catalog (ADR-240).
const tricksMax = 5

// The bag-o-trix catalog as a fleet_query source (ADR-240): where's free
// words are the task, repo=DIR adds that repo's stack as a tiebreak.
func init() { querySources["tricks"] = querySource{Render: queryTricks} }

func queryTricks(s *Server, terms []qterm, limit int) string {
	var words []string
	repo := ""
	for _, t := range terms {
		switch t.key {
		case "":
			words = append(words, t.val)
		case "repo":
			repo = t.raw
		default:
			words = append(words, t.key+" "+t.val)
		}
	}
	if len(words) == 0 {
		return "tricks: give the task's words in where, e.g. where=\"retry flaky CI on branches\" (repo=DIR ranks that repo's stack first)\n"
	}
	c, err := trix.OpenConfigured(s.callCtx(), s.F.Home, false)
	switch {
	case len(c.Tricks) == 0 && err != nil:
		return fmt.Sprintf("tricks: unreadable: %v\n", err)
	case len(c.Tricks) == 0:
		return "tricks: the catalog is empty; set [trix] sources in the config (fleet trix refresh)\n"
	}
	var tags []string
	if repo != "" {
		tags = trix.RepoTags(repo)
	}
	return "tricks:\n" + trix.Brief(c.Query(strings.Join(words, " "), tags, min(limit, tricksMax)))
}

package clara

import (
	"fmt"
	"strings"
)

// Render is the board as text: open cards, what needs someone first, ready
// cards marked; backlog and done only with all. limit caps the cards (0 =
// no cap).
func Render(b Board, all bool, limit int) string {
	var sb strings.Builder
	counts := map[string]int{}
	ready := 0
	for _, c := range b.Cards {
		counts[c.Status]++
		if c.Ready {
			ready++
		}
	}
	fmt.Fprintf(&sb, "%s board %q in %s: %d ready, %d in progress, %d blocked, %d in review, %d todo, %d backlog, %d done\n",
		b.Key, b.Name, b.Dir, ready, counts["in_progress"], counts["blocked"], counts["in_review"], counts["todo"], counts["backlog"], counts["done"])
	shown, cut := 0, 0
	for _, c := range b.Cards {
		if !all && (c.Status == "backlog" || c.Status == "done") {
			continue
		}
		if limit > 0 && shown == limit {
			cut++
			continue
		}
		shown++
		sb.WriteString(line(c))
	}
	if cut > 0 {
		fmt.Fprintf(&sb, "… %d more (raise the limit)\n", cut)
	}
	for _, p := range b.Problems {
		fmt.Fprintf(&sb, "problem: %s (clara doctor --fix)\n", p)
	}
	if ready > 0 {
		fmt.Fprintf(&sb, "Claim: clara -C %s claim <ID> --as agent:<name>, then commit and push .clara (rules: .clara/docs/conventions.md)\n", b.Dir)
	}
	return sb.String()
}

func line(c Card) string {
	state := c.Status
	if c.Ready {
		state = "READY"
	}
	who := c.Assignee
	if who == "" {
		who = "-"
	}
	s := fmt.Sprintf("  %-9s %-11s %s  %-18s %s", c.ID, state, c.Priority, who, c.Title)
	if c.Question != "" {
		s += "  ? " + c.Question
	}
	if c.Status == "todo" && !c.Ready && len(c.DependsOn) > 0 {
		s += "  (after " + strings.Join(c.DependsOn, ", ") + ")"
	}
	return s + "\n"
}

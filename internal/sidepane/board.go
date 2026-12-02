package sidepane

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

// boardView is the built-in view: the agents on the board by status.
var boardView = View{Name: "board", Title: "Fleet board", Line: "the agents by status, how long, their last line",
	Defaults: Config{Every: 10 * time.Second}, Render: renderBoard}

func renderBoard(_ context.Context, r Req) (string, error) {
	b := board.NewStore(r.Home).Load()
	as := make([]*board.Agent, 0, len(b.Agents))
	for _, a := range b.Agents {
		as = append(as, a)
	}
	return boardBody(as, r.Now, r.Width), nil
}

// boardBody lists agents grouped by status, the groups by name, each
// agent's name, time in that status and last line.
func boardBody(as []*board.Agent, now time.Time, width int) string {
	if len(as) == 0 {
		return st.dim.Render("no agents") + "\n"
	}
	slices.SortFunc(as, func(a, b *board.Agent) int {
		return cmp.Or(cmp.Compare(a.Status, b.Status), cmp.Compare(a.Name, b.Name))
	})
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d agents\n", len(as))
	status := ""
	for _, a := range as {
		if a.Status != status {
			status = a.Status
			fmt.Fprintf(&sb, "\n%s\n", st.head.Render(cmp.Or(status, "unknown")))
		}
		line := fmt.Sprintf("  %-16s %5s  ", clip(a.Name, 16), board.Age(now.Sub(a.StatusSince)))
		sb.WriteString(line + st.dim.Render(clip(a.LastLine, max(width-len(line), 10))) + "\n")
	}
	return sb.String()
}

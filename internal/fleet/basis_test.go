package fleet

import (
	"testing"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
)

func TestBasisNote(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, effort, prompt string
		queued, noWT         bool
		warn                 bool
	}{
		{"queued, default effort, worktree", "", "Write the design for X.", true, false, true},
		{"queued, default effort, no worktree", "", "Write the design for X.", true, true, false},
		{"pro without basis", "pro", "Write the design for X.", false, false, true},
		{"standard without basis", "standard", "Research Y.", false, false, true},
		{"light errand", "light", "Rename the file.", false, false, false},
		{"no prompt", "pro", "", false, false, false},
		{"basis line", "pro", "Design X.\nBASIS: RFC 9110, ADR-12", false, false, false},
		{"bulleted, lower case", "pro", "Design X.\n- basis: not needed", false, false, false},
		{"basis mid-line is not a line", "pro", "Design X on the basis: of nothing", false, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := &board.Agent{Effort: c.effort, NoWorktree: c.noWT}
			if c.queued {
				a.Status = string(status.Queued)
			}
			got := BasisNote(a, c.prompt) != ""
			if got != c.warn {
				t.Errorf("BasisNote warn = %v, want %v", got, c.warn)
			}
		})
	}
}

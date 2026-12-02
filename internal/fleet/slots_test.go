package fleet

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

// With an errand lane, busy errands come off the adaptive work cap: the
// cap is compared against work agents only, so counting errands in it
// would start work past a hot-CPU hold (ADR-273).
func TestAutoCapChargesErrands(t *testing.T) {
	orig := cpuReading
	t.Cleanup(func() { cpuReading = orig })
	cpuReading = func() (float64, float64) { return 16, 40 } // hot: hold at busy
	for _, c := range []struct {
		errands, want int
	}{
		{2, 3}, // 5 busy, 2 of them errands in their own lane
		{0, 5}, // no errand lane: errands are work
	} {
		f := queueFleet(t, 1)
		os.WriteFile(os.Getenv("FLEET_CONFIG"), fmt.Appendf(nil, "[defaults]\nmax_working_auto = 8\nmax_errands = %d\n", c.errands), 0o644)
		now := time.Now()
		f.Store.Update(func(b *board.Board) error {
			for i := range 5 {
				name := fmt.Sprintf("a%d", i)
				b.Agents[name] = &board.Agent{Name: name, Status: "working", NoWorktree: i < 2, Errand: i < 2, Effort: "light", Created: now, StatusSince: now}
			}
			return nil
		})
		if got := f.MaxWorking(); got != c.want {
			t.Errorf("max_errands %d: cap %d, want %d", c.errands, got, c.want)
		}
	}
}

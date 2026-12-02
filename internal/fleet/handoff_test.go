package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

// ADR-267: a pro agent whose only work left is its committed fleet/ branch,
// pushed as it is, passes the done gate as a CI handoff; unpushed, it bounces.
func TestDoneGateHandsPushedBranchToCI(t *testing.T) {
	for _, tc := range []struct {
		name string
		push bool
	}{{"pushed", true}, {"not pushed", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir, told, _ := gateFleet(t, "pro")
			remote := t.TempDir()
			git(t, remote, "init", "-q", "--bare")
			git(t, dir, "remote", "add", "origin", "https://github.com/o/r.git")
			git(t, dir, "config", "url."+remote+".insteadOf", "https://github.com/o/r.git")
			git(t, dir, "checkout", "-q", "-b", "fleet/wh")
			os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
			git(t, dir, "add", "g")
			git(t, dir, "commit", "-q", "-m", "g")
			if tc.push {
				git(t, dir, "push", "-q", "-u", "origin", "fleet/wh")
			}
			f.Store.Update(func(b *board.Board) error {
				b.Agents["w"].Worktree = &board.Worktree{Path: dir, Branch: "fleet/wh"}
				return nil
			})
			if _, err := f.Report("w", "done", "shipped"); err != nil {
				t.Fatal(err)
			}
			h := f.Handoff("w")
			if !tc.push {
				if h != nil || len(*told) != 1 {
					t.Fatalf("unpushed: handoff %+v told %q", h, *told)
				}
				return
			}
			if h == nil || h.Branch != "fleet/wh" || h.Dir != dir || len(*told) != 0 {
				t.Fatalf("handoff %+v told %q", h, *told)
			}
			if got := lastReport(t, f); !strings.HasPrefix(got, "done: ") || !strings.Contains(got, "handed to CI merge") {
				t.Fatalf("report %q", got)
			}
		})
	}
}

// One CI poll per HandoffPoll, however many refreshes ask; a red run goes
// back to the agent and ends the handoff.
func TestHandoffPollOnceThenBack(t *testing.T) {
	f, _, told, _ := gateFleet(t, "pro")
	polls := 0
	f.RunHandoff = func(string) error { polls++; return nil }
	f.Store.Update(func(b *board.Board) error {
		setHandoff(b, "w", &board.Handoff{Branch: "fleet/wh", Head: "abc", Since: time.Now()})
		return nil
	})
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(time.Second), now.Add(HandoffPoll)} {
		f.sweepHandoffs(at)
	}
	if polls != 2 {
		t.Fatalf("polls %d, want 2", polls)
	}
	f.HandoffBack("w", "CI failure on its head", "FAIL TestX")
	a := f.Store.Load().Agents["w"]
	if f.Handoff("w") != nil || a.Report.State != "progress" || len(*told) != 1 || !strings.Contains((*told)[0], "FAIL TestX") {
		t.Fatalf("back: report %+v told %q", a.Report, *told)
	}
}

// A handoff outlives its agent's close: a red run for a closed agent goes to
// the admiral as blocked.
func TestHandoffBackForClosedAgentBlocks(t *testing.T) {
	f, _, told, _ := gateFleet(t, "pro")
	f.Store.Update(func(b *board.Board) error {
		setHandoff(b, "gone", &board.Handoff{Branch: "fleet/gone", Head: "abc", Since: time.Now()})
		return nil
	})
	f.HandoffBack("gone", "CI failure on its head", "")
	if got := lastReport(t, f); !strings.HasPrefix(got, "blocked: ") || f.Handoff("gone") != nil || len(*told) != 0 {
		t.Fatalf("report %q told %q", got, *told)
	}
}

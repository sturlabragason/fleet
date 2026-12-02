package fleet

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/followup"
)

func TestAgentStall(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-2*time.Hour), now.Add(-5*time.Minute)
	cases := []struct {
		name  string
		a     board.Agent
		stuck string
	}{
		{"queued long", board.Agent{Status: "queued", Created: old}, "queued, not started"},
		{"queued just now", board.Agent{Status: "queued", Created: fresh}, ""},
		{"question unanswered", board.Agent{Status: "idle", Report: &board.Report{State: "question", At: old}}, "its question is unanswered"},
		{"question fresh", board.Agent{Status: "idle", Report: &board.Report{State: "question", At: fresh}}, ""},
		{"working", board.Agent{Status: "working", StatusSince: old}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.a.Name = "x"
			it, ok := agentStall(&c.a, now)
			if got := map[bool]string{true: it.Stuck}[ok]; got != c.stuck {
				t.Errorf("stuck = %q, want %q", got, c.stuck)
			}
		})
	}
}

// A done or closed agent's branch with work main lacks is a stall; once
// merged, or deleted, it is not.
func TestUnmergedBranch(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("branch", "fleet/x")
	git("checkout", "-q", "fleet/x")
	git("commit", "-q", "--allow-empty", "-m", "work")
	git("checkout", "-q", "main")
	now := time.Now()
	a := &board.Agent{Name: "x", StatusSince: now.Add(-2 * time.Hour), Report: &board.Report{State: "done", At: now.Add(-2 * time.Hour)},
		Worktree: &board.Worktree{Branch: "fleet/x", Repo: repo, Path: repo + ".wt/x"}}
	items := unmerged([]*board.Agent{a}, now)
	if len(items) != 1 || items[0].Stage != followup.Done || !strings.Contains(items[0].Stuck, "fleet/x not merged") {
		t.Fatalf("items = %+v, want fleet/x done, not merged", items)
	}
	git("merge", "-q", "--ff-only", "fleet/x")
	if items := unmerged([]*board.Agent{a}, now); len(items) != 0 {
		t.Fatalf("merged branch still listed: %+v", items)
	}
	a.Worktree.Branch = "fleet/gone"
	if items := unmerged([]*board.Agent{a}, now); len(items) != 0 {
		t.Fatalf("deleted branch listed: %+v", items)
	}
}

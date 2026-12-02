package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func TestSnapshotAndRollback(t *testing.T) {
	repo := testRepo(t)
	ctx := t.Context()
	write(t, repo, ".gitignore", "*.log\n")
	run(t, repo, "add", ".gitignore")
	run(t, repo, "commit", "-q", "-m", "ignore")
	head := gitOut(t, repo, "rev-parse", "HEAD")

	// Turn 1: a staged edit, an unstaged edit, an untracked and an ignored file.
	write(t, repo, "a.go", "a1\n")
	run(t, repo, "add", "a.go")
	write(t, repo, "new.go", "n1\n")
	write(t, repo, "x.log", "log\n")
	status := gitOut(t, repo, "status", "--porcelain")
	c1, made, err := Snapshot(ctx, repo, "ag")
	if err != nil || !made || c1.N != 1 {
		t.Fatalf("first snapshot = %+v %v %v", c1, made, err)
	}
	if got := gitOut(t, repo, "status", "--porcelain"); got != status || gitOut(t, repo, "rev-parse", "HEAD") != head {
		t.Fatalf("snapshot changed the worktree: %q, want %q", got, status)
	}
	files := gitOut(t, repo, "ls-tree", "-r", "--name-only", c1.Commit)
	if !strings.Contains(files, "new.go") || strings.Contains(files, "x.log") {
		t.Fatalf("checkpoint files = %q, want new.go and no x.log", files)
	}
	if parent := gitOut(t, repo, "rev-parse", c1.Commit+"^"); parent != head {
		t.Errorf("checkpoint parent = %s, want HEAD %s", parent, head)
	}
	if c, made, _ := Snapshot(ctx, repo, "ag"); made || c.N != 1 {
		t.Errorf("unchanged snapshot made %+v", c)
	}

	// Turn 2: more edits, then roll back to the previous turn.
	write(t, repo, "a.go", "a2\n")
	os.Remove(filepath.Join(repo, "new.go"))
	write(t, repo, "other.go", "o\n")
	saved, to, err := Rollback(ctx, repo, "ag", 0)
	if err != nil || saved.N != 2 || to.N != 1 {
		t.Fatalf("rollback = saved %d to %d, %v", saved.N, to.N, err)
	}
	for name, want := range map[string]string{"a.go": "a1\n", "new.go": "n1\n", "x.log": "log\n"} {
		if got := read(t, repo, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "other.go")); !os.IsNotExist(err) {
		t.Errorf("other.go survived the rollback: %v", err)
	}
	if gitOut(t, repo, "rev-parse", "HEAD") != head || gitOut(t, repo, "diff", "--cached", "--name-only") != "" {
		t.Error("rollback moved HEAD or left the index off HEAD")
	}

	// Undo: back to the state saved before the rollback.
	if _, _, err := Rollback(ctx, repo, "ag", saved.N); err != nil {
		t.Fatal(err)
	}
	if read(t, repo, "a.go") != "a2\n" || read(t, repo, "other.go") != "o\n" {
		t.Error("undo did not restore turn 2")
	}
	if _, _, err := Rollback(ctx, repo, "ag", 99); !errors.Is(err, ErrNoCheckpoint) {
		t.Errorf("rollback to 99: %v, want ErrNoCheckpoint", err)
	}
}

func TestRollbackStepsBack(t *testing.T) {
	repo := testRepo(t)
	for _, body := range []string{"t1", "t2", "t3"} {
		write(t, repo, "a.go", body)
		if _, _, err := Snapshot(t.Context(), repo, "ag"); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"t2", "t1"} {
		if _, _, err := Rollback(t.Context(), repo, "ag", 0); err != nil {
			t.Fatal(err)
		}
		if got := read(t, repo, "a.go"); got != want {
			t.Fatalf("a.go = %q, want %q", got, want)
		}
	}
}

func TestSnapshotPrunes(t *testing.T) {
	repo := testRepo(t)
	for i := range CheckpointKeep + 3 {
		write(t, repo, "a.go", strings.Repeat("x", i+1))
		if _, _, err := Snapshot(t.Context(), repo, "ag"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := Snapshot(t.Context(), repo, "ag2"); err != nil {
		t.Fatal(err)
	}
	cs, err := Checkpoints(t.Context(), repo, "ag")
	if err != nil || len(cs) != CheckpointKeep || cs[0].N != 4 || cs[len(cs)-1].N != CheckpointKeep+3 {
		t.Fatalf("checkpoints = %d (%v), want the last %d", len(cs), err, CheckpointKeep)
	}
}

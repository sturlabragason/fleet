package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/board"
)

// A repo with one ADR on main, so "next free" has something to read.
func adrRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "DESIGN.md"), []byte("**ADR-42: fixtures**\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "DESIGN.md")
	git("commit", "-qm", "design")
	return dir
}

func TestADRClaimPrintsTheNumberAndListsIt(t *testing.T) {
	t.Setenv("FLEET_HOME", t.TempDir())
	t.Setenv("TMUX_PANE", "") // not an agent pane
	repo := adrRepo(t)

	out := captureOut(t, func() error { return cmdADR([]string{"claim", "--for", "a1", "-C", repo}) })
	n := strings.TrimSpace(out)
	if n != "51" { // the seeded hand-outs top out at ADR-50
		t.Fatalf("claim printed %q, want 51", n)
	}
	out = captureOut(t, func() error { return cmdADR([]string{"ls", "-C", repo}) })
	if !strings.Contains(out, "51") || !strings.Contains(out, "a1") {
		t.Fatalf("ls output %q, want the claim for a1", out)
	}
	if err := cmdADR([]string{"release", "51", "-C", repo}); err != nil {
		t.Fatal(err)
	}
	out = captureOut(t, func() error { return cmdADR([]string{"ls", "--json", "-C", repo}) })
	if strings.Contains(out, "\"n\": 51") {
		t.Fatalf("ADR-51 still listed after release: %s", out)
	}
}

func TestADRRejectsBadInput(t *testing.T) {
	t.Setenv("FLEET_HOME", t.TempDir())
	repo := adrRepo(t)
	for name, args := range map[string][]string{
		"no subcommand":  {},
		"unknown":        {"nope"},
		"release no arg": {"release", "-C", repo},
		"release NaN":    {"release", "x", "-C", repo},
		"not a repo":     {"claim", "-C", t.TempDir()},
		"claim extra":    {"claim", "someone", "-C", repo},
		"ls extra":       {"ls", "51", "-C", repo},
		"release --for":  {"release", "51", "--for", "x", "-C", repo},
		"claim --json":   {"claim", "--json", "-C", repo},
	} {
		if err := cmdADR(args); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// captureOut runs fn with stdout redirected and returns what it printed.
func captureOut(t *testing.T, fn func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	w.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	r.Close()
	if runErr != nil {
		t.Fatal(runErr)
	}
	return b.String()
}

// fleet#40: fleet merge stops before the rebase when the branch's new ADR
// number is on main or another agent's live claim, and names the fix.
func TestMergeStopsOnATakenADRNumber(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_HOME", home)
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "none.toml"))
	t.Setenv("TMUX_PANE", "")
	repo := adrRepo(t)
	wt := adrWorktree(t, repo, "x", "51")

	// Another agent holds ADR-51 in the lock.
	if err := cmdADR([]string{"claim", "--for", "other", "-C", repo}); err != nil {
		t.Fatal(err)
	}
	out := captureOut(t, func() error { return cmdMerge([]string{"--dry-run", "-C", wt}) })
	if !strings.HasPrefix(out, "1. ADR-51 is taken (claimed by other): run `fleet adr claim`") {
		t.Fatalf("dry-run output:\n%s", out)
	}

	// Now it is on main too.
	addADR(t, repo, "51")
	head, branch := gitIn(t, repo, "rev-parse", "main"), gitIn(t, wt, "rev-parse", "HEAD")
	out = captureOut(t, func() error { return cmdMerge([]string{"--dry-run", "--json", "-C", wt}) })
	if !strings.Contains(out, `"adr_taken"`) || !strings.Contains(out, "already on main") {
		t.Fatalf("dry-run JSON:\n%s", out)
	}
	if err := cmdMerge([]string{"--check", "", "-C", wt}); err == nil {
		t.Fatal("merge with a taken ADR number should fail")
	}
	if now := gitIn(t, repo, "rev-parse", "main"); now != head {
		t.Fatal("main moved although the ADR number was taken")
	}
	if now := gitIn(t, wt, "rev-parse", "HEAD"); now != branch {
		t.Fatal("branch was rebased although the merge stopped")
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// addADR commits a new ADR-n entry to dir's DESIGN.md.
func addADR(t *testing.T, dir, n string) {
	t.Helper()
	f := filepath.Join(dir, "DESIGN.md")
	b, _ := os.ReadFile(f)
	if err := os.WriteFile(f, append(b, []byte("\n**ADR-"+n+": x**\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "commit", "-qam", "ADR-"+n+" in "+filepath.Base(dir))
}

// adrWorktree is agent's fleet/<agent> worktree of repo, adding ADR-n.
func adrWorktree(t *testing.T, repo, agent, n string) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), agent)
	gitIn(t, repo, "worktree", "add", "-q", "-b", "fleet/"+agent, wt)
	addADR(t, wt, n)
	return wt
}

// A lead claims a number under its own name and puts it in the worker's
// prompt; the worker takes it and merges without release-and-reclaim.
func TestADRTakeHandsALeadsClaimToTheWorker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_HOME", home)
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "none.toml"))
	t.Setenv("TMUX_PANE", "")
	if err := board.NewStore(home).Update(func(b *board.Board) error {
		b.Agents["x"] = &board.Agent{LeadBy: "lead"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	repo := adrRepo(t)
	wt := adrWorktree(t, repo, "x", "51")
	if err := cmdADR([]string{"claim", "--for", "lead", "-C", repo}); err != nil {
		t.Fatal(err)
	}
	out := captureOut(t, func() error { return cmdMerge([]string{"--dry-run", "-C", wt}) })
	if !strings.Contains(out, "claimed by lead") || !strings.Contains(out, "fleet adr claim --take 51") {
		t.Fatalf("dry-run before take should name the holder and --take:\n%s", out)
	}

	if err := cmdADR([]string{"claim", "--take", "51", "--for", "y", "-C", repo}); err == nil || !strings.Contains(err.Error(), "claimed by lead") {
		t.Fatalf("take by an agent lead does not lead: err = %v", err)
	}
	out = captureOut(t, func() error { return cmdADR([]string{"claim", "--take", "51", "--for", "x", "-C", repo}) })
	if strings.TrimSpace(out) != "51" {
		t.Fatalf("take printed %q, want 51", out)
	}
	out = captureOut(t, func() error { return cmdMerge([]string{"--dry-run", "-C", wt}) })
	if strings.Contains(out, "ADR-51 is taken") {
		t.Fatalf("dry-run still stops on ADR-51 after take:\n%s", out)
	}
}

func TestADRIndexCheckFollowsTheADRFile(t *testing.T) {
	repo := adrRepo(t)
	if err := checkADRIndex(repo); err != nil {
		t.Fatalf("a repo with no [adr] index must pass: %v", err)
	}
	design := filepath.Join(repo, "DESIGN.md")
	if err := os.Rename(design, design+".off"); err != nil {
		t.Fatal(err)
	}
	if err := checkADRIndex(repo); err != nil {
		t.Fatalf("a repo with no ADR file and no index must pass: %v", err)
	}
	if err := os.Rename(design+".off", design); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".fleet/repo.toml", "[adr]\nindex = \"idx.md\"\n")
	steps := []struct {
		args  []string
		stale bool
	}{
		{[]string{"index", "--check", "-C", repo}, true}, // not written yet
		{[]string{"index", "--write", "-C", repo}, false},
		{[]string{"index", "--check", "-C", repo}, false},
	}
	for _, s := range steps {
		if err := cmdADR(s.args); (err != nil) != s.stale {
			t.Fatalf("%v: err %v, want stale=%v", s.args, err, s.stale)
		}
	}
	write("DESIGN.md", "**ADR-42: fixtures**\n\n**ADR-43: more**\nDecision: yes.\n")
	if err := checkADRIndex(repo); err == nil {
		t.Fatal("a new ADR must make the index stale")
	}
}

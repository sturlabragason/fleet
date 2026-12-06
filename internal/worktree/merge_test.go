package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// mergeRepo builds a repo whose main checkout has a CHANGELOG and a code file,
// plus one worktree per name, and returns the repo path and the worktrees.
func mergeRepo(t *testing.T, names ...string) (string, map[string]string) {
	t.Helper()
	repo := testRepo(t)
	write(t, repo, "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- base line\n")
	write(t, repo, "code.go", "package code\n\nconst A = 1\n")
	run(t, repo, "add", ".")
	run(t, repo, "commit", "-q", "-m", "seed")
	wts := map[string]string{}
	for _, n := range names {
		p := filepath.Join(filepath.Dir(repo), "repo.wt", n)
		run(t, repo, "worktree", "add", "-q", "-b", "fleet/"+n, p)
		wts[n] = p
	}
	return repo, wts
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Two agents both add a line to the top of today's CHANGELOG section. The
// first merges cleanly; the second hits the conflict every parallel merge hits
// and must resolve it in place, keeping both lines.
func TestMergeSharedDocConflict(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	for _, n := range []string{"a", "b"} {
		write(t, wts[n], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from "+n+"\n- base line\n")
		write(t, wts[n], n+".go", "package "+n+"\n")
		run(t, wts[n], "add", ".")
		run(t, wts[n], "commit", "-q", "-m", "feat: "+n)
	}
	checked := map[string]int{}
	check := func(dir string) error { checked[dir]++; return nil }

	if _, err := Merge(Options{Dir: wts["a"], Check: check}); err != nil {
		t.Fatalf("first merge: %v", err)
	}
	p, err := Merge(Options{Dir: wts["b"], Check: check})
	if err != nil {
		t.Fatalf("second merge: %v", err)
	}
	if p.Base != "main" || realPath(p.BaseDir) != realPath(repo) {
		t.Fatalf("plan %+v", p)
	}
	got := read(t, repo, "CHANGELOG.md")
	want := "# What's new\n\n## 2026-11-05\n- from b\n- from a\n- base line\n"
	if got != want {
		t.Fatalf("CHANGELOG after both merges:\n%q\nwant\n%q", got, want)
	}
	for _, n := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(repo, n+".go")); err != nil {
			t.Errorf("%s.go did not reach main: %v", n, err)
		}
		if _, err := os.Stat(wts[n]); err != nil {
			t.Errorf("worktree %s was removed: %v", n, err)
		}
	}
	// Each merge checks the branch and then main again (ADR-48).
	if checked[wts["b"]] != 1 || checked[realPath(repo)]+checked[repo] < 2 {
		t.Fatalf("checks run: %v", checked)
	}
	// The commit replayed through the conflict still gets its trailer.
	if out, _ := git(repo, "log", "-1", "--format=%(trailers:key=Fleet-Agent,valueonly)", "main"); strings.TrimSpace(out) != "b" {
		t.Fatalf("Fleet-Agent after a resolved conflict: %q", out)
	}
	// Nothing was pushed: the repo has no remote and no stray refs.
	if out, _ := git(repo, "remote"); strings.TrimSpace(out) != "" {
		t.Fatalf("remote %q", out)
	}
}

// #43: a branch adds a CHANGELOG line under ADR-1, main takes ADR-1 first, and
// the branch renumbers to ADR-2 in a second commit. Replaying the renumber
// conflicts too; the old ADR-1 line it removed must not survive beside it.
func TestMergeRenumberLeavesNoOldLine(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	write(t, wts["a"], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from a (ADR-1)\n- base line\n")
	run(t, wts["a"], "commit", "-qam", "feat: a")
	write(t, wts["b"], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from b (ADR-1)\n- base line\n")
	run(t, wts["b"], "commit", "-qam", "feat: b")
	write(t, wts["b"], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from b (ADR-2)\n- base line\n")
	run(t, wts["b"], "commit", "-qam", "docs: renumber")
	run(t, wts["b"], "config", "merge.conflictStyle", "merge")

	if _, err := Merge(Options{Dir: wts["a"]}); err != nil {
		t.Fatalf("first merge: %v", err)
	}
	if _, err := Merge(Options{Dir: wts["b"]}); err != nil {
		t.Fatalf("second merge: %v", err)
	}
	got := read(t, repo, "CHANGELOG.md")
	want := "# What's new\n\n## 2026-11-05\n- from b (ADR-2)\n- from a (ADR-1)\n- base line\n"
	if got != want {
		t.Fatalf("CHANGELOG after renumber merge:\n%q\nwant\n%q", got, want)
	}
}

// A conflict outside the two shared docs is a real overlap: the rebase aborts,
// the branch is untouched, and the error names the file and the other worktree.
func TestMergeNonDocConflictAborts(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	for _, n := range []string{"a", "b"} {
		write(t, wts[n], "code.go", "package code\n\nconst A = "+n+"\n")
		run(t, wts[n], "commit", "-q", "-am", "feat: "+n)
	}
	if _, err := Merge(Options{Dir: wts["a"]}); err != nil {
		t.Fatalf("first merge: %v", err)
	}
	before, _ := revParse(wts["b"], "HEAD")
	mainBefore, _ := revParse(repo, "main")

	_, err := Merge(Options{Dir: wts["b"]})
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("want a ConflictError, got %v", err)
	}
	if len(ce.Files) != 1 || ce.Files[0] != "code.go" {
		t.Fatalf("files %q", ce.Files)
	}
	if !strings.Contains(ce.Error(), "rebase aborted") {
		t.Fatalf("message %q", ce.Error())
	}
	// Aborted cleanly: no rebase left in progress, branch and main unmoved.
	if after, _ := revParse(wts["b"], "HEAD"); after != before {
		t.Fatalf("branch moved: %s -> %s", before, after)
	}
	if after, _ := revParse(repo, "main"); after != mainBefore {
		t.Fatalf("main moved: %s -> %s", mainBefore, after)
	}
	if u, err := unmergedFiles(wts["b"]); err != nil || len(u) != 0 {
		t.Fatalf("unmerged left behind: %v %v", u, err)
	}
	if _, err := os.Stat(filepath.Join(wts["b"], ".git")); err != nil {
		t.Fatalf("worktree b damaged: %v", err)
	}
}

func TestMergeRefusesDirtyOrMain(t *testing.T) {
	repo, wts := mergeRepo(t, "a")
	if _, err := Merge(Options{Dir: repo}); err == nil || !strings.Contains(err.Error(), "already on main") {
		t.Fatalf("merging from main: %v", err)
	}
	write(t, wts["a"], "code.go", "package code\n\nconst A = 9\n")
	if _, err := Merge(Options{Dir: wts["a"]}); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("dirty worktree: %v", err)
	}
}

// Uncommitted files in the main checkout refuse the merge only when the branch
// changes them too, untracked ones included; anything else is left alone.
func TestMergeDirtyMainOnlyOnOverlap(t *testing.T) {
	cases := []struct {
		name, file, body string
		refuse           bool
	}{
		{name: "unrelated tracked", file: "CHANGELOG.md", body: "# local\n"},
		{name: "unrelated untracked", file: "scratch.txt", body: "x\n"},
		{name: "same tracked", file: "code.go", body: "package code\n\nconst A = 7\n", refuse: true},
		{name: "same untracked", file: "a.go", body: "package local\n", refuse: true},
		// Untracked in both checkouts: the merge never writes it.
		{name: "untracked in both", file: "notes.txt", body: "mine\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, wts := mergeRepo(t, "a")
			write(t, wts["a"], "code.go", "package code\n\nconst A = 2\n")
			write(t, wts["a"], "a.go", "package a\n")
			run(t, wts["a"], "add", ".")
			run(t, wts["a"], "commit", "-q", "-m", "feat: a")
			write(t, wts["a"], "notes.txt", "agent scratch\n")
			write(t, repo, c.file, c.body)

			p, err := NewPlan(wts["a"])
			if err != nil {
				t.Fatal(err)
			}
			steps := strings.Join(p.Steps(), "\n")
			_, err = Merge(Options{Dir: wts["a"]})
			if !c.refuse {
				if err != nil || len(p.BaseDirty) != 0 {
					t.Fatalf("unrelated dirty file refused the merge: %v %v", err, p.BaseDirty)
				}
				if got := read(t, repo, c.file); got != c.body {
					t.Fatalf("local change lost: %q", got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.file) {
				t.Fatalf("want a refusal naming %s, got %v", c.file, err)
			}
			if !strings.Contains(steps, "uncommitted changes to "+c.file) {
				t.Fatalf("dry run does not show the refusal:\n%s", steps)
			}
		})
	}
}

// A failing check stops the merge before main is touched.
func TestMergeFailedCheckDoesNotTouchMain(t *testing.T) {
	repo, wts := mergeRepo(t, "a")
	write(t, wts["a"], "a.go", "package a\n")
	run(t, wts["a"], "add", ".")
	run(t, wts["a"], "commit", "-q", "-m", "feat: a")
	before, _ := revParse(repo, "main")
	boom := errors.New("vet failed")
	_, err := Merge(Options{Dir: wts["a"], Check: func(string) error { return boom }})
	if !errors.Is(err, boom) {
		t.Fatalf("want the check error, got %v", err)
	}
	if after, _ := revParse(repo, "main"); after != before {
		t.Fatalf("main moved on a failed check")
	}
}

// DESIGN.md §14 appends ADRs at the bottom in ascending order, so the base's
// entry stays above ours — the opposite of the CHANGELOG (review finding 1).
func TestMergeDesignConflictKeepsAscendingOrder(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	const base = "## 14. Decisions\n\n**ADR-1: one**\nbody\n"
	write(t, repo, "DESIGN.md", base)
	run(t, repo, "add", "DESIGN.md")
	run(t, repo, "commit", "-q", "-m", "design")
	for _, n := range []string{"a", "b"} {
		run(t, wts[n], "rebase", "-q", "main")
		write(t, wts[n], "DESIGN.md", base+"\n**ADR-"+map[string]string{"a": "2", "b": "3"}[n]+": "+n+"**\nbody\n")
		run(t, wts[n], "commit", "-q", "-am", "adr "+n)
	}
	if _, err := Merge(Options{Dir: wts["a"]}); err != nil {
		t.Fatalf("first merge: %v", err)
	}
	if _, err := Merge(Options{Dir: wts["b"]}); err != nil {
		t.Fatalf("second merge: %v", err)
	}
	got := read(t, repo, "DESIGN.md")
	if i, j := strings.Index(got, "ADR-2"), strings.Index(got, "ADR-3"); i < 0 || j < 0 || i > j {
		t.Fatalf("ADRs out of order:\n%s", got)
	}
}

// main moving while the checks run costs a retry, not a failed merge.
func TestMergeRetriesWhenMainMoves(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	for _, n := range []string{"a", "b"} {
		write(t, wts[n], n+".go", "package "+n+"\n")
		run(t, wts[n], "add", ".")
		run(t, wts[n], "commit", "-q", "-m", "feat: "+n)
	}
	calls := 0
	check := func(string) error {
		// The first check on b's branch is where a lands on main.
		if calls++; calls == 1 {
			if _, err := Merge(Options{Dir: wts["a"]}); err != nil {
				t.Errorf("a's merge: %v", err)
			}
		}
		return nil
	}
	if _, err := Merge(Options{Dir: wts["b"], Check: check}); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if calls < 3 {
		t.Fatalf("checks run %d times: expected a retry (branch, branch again, main)", calls)
	}
	for _, n := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(repo, n+".go")); err != nil {
			t.Errorf("%s.go missing from main: %v", n, err)
		}
	}
}

// A base that keeps moving gives up after Retries rather than spinning.
func TestMergeGivesUpWhenMainNeverSettles(t *testing.T) {
	repo, wts := mergeRepo(t, "a")
	write(t, wts["a"], "a.go", "package a\n")
	run(t, wts["a"], "add", ".")
	run(t, wts["a"], "commit", "-q", "-m", "feat: a")
	n := 0
	check := func(string) error {
		n++
		write(t, repo, "moving.go", "package code\n\nconst N = "+strconv.Itoa(n)+"\n")
		run(t, repo, "add", ".")
		run(t, repo, "commit", "-q", "-m", "main moves")
		return nil
	}
	_, err := Merge(Options{Dir: wts["a"], Check: check, Retries: 2})
	if err == nil || !strings.Contains(err.Error(), "moved during each of 2 attempts") {
		t.Fatalf("want a give-up error, got %v", err)
	}
	if u, e := unmergedFiles(wts["a"]); e != nil || len(u) != 0 {
		t.Fatalf("left mid-rebase: %v %v", u, e)
	}
}

// Every commit fleet merge lands for fleet/<name> carries one Fleet-Agent
// trailer naming the agent (ADR-137): added where missing, never doubled,
// other trailers kept, empty commits too, whether or not main moved.
func TestMergeAddsFleetAgentTrailer(t *testing.T) {
	for _, mainMoved := range []bool{false, true} {
		t.Run("main moved "+strconv.FormatBool(mainMoved), func(t *testing.T) {
			repo, wts := mergeRepo(t, "a")
			write(t, wts["a"], "a.go", "package a\n")
			run(t, wts["a"], "add", ".")
			run(t, wts["a"], "commit", "-q", "-m", "feat: a\n\nbody\n\nAssisted-by: test")
			write(t, wts["a"], "a.go", "package a\n\nconst A = 1\n")
			run(t, wts["a"], "commit", "-q", "-am", "fix: a\n\nFleet-Agent: other")
			run(t, wts["a"], "commit", "-q", "--allow-empty", "-m", "chore: empty")
			if mainMoved {
				write(t, repo, "m.go", "package m\n")
				run(t, repo, "add", ".")
				run(t, repo, "commit", "-q", "-m", "main moved")
			}
			if _, err := Merge(Options{Dir: wts["a"]}); err != nil {
				t.Fatalf("merge: %v", err)
			}
			out, err := git(repo, "log", "--format=%s|%(trailers:key=Fleet-Agent,valueonly,separator=+)|%(trailers:key=Assisted-by,valueonly,separator=+)", "main", "-n3")
			if err != nil {
				t.Fatal(err)
			}
			want := "chore: empty|a|\nfix: a|other|\nfeat: a|a|test\n"
			if out != want {
				t.Fatalf("main log:\n%q\nwant\n%q", out, want)
			}
		})
	}
}

package worktree

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanDryRun(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	write(t, wts["a"], "code.go", "package code\n\nconst A = 2\n")
	run(t, wts["a"], "commit", "-q", "-am", "feat: a")
	write(t, wts["b"], "code.go", "package code\n\nconst A = 3\n")
	write(t, wts["b"], "b.go", "package b\n")
	run(t, wts["b"], "add", ".")
	run(t, wts["b"], "commit", "-q", "-m", "feat: b")

	p, err := NewPlan(wts["b"])
	if err != nil {
		t.Fatal(err)
	}
	if p.Branch != "fleet/b" || p.Base != "main" || p.Ahead != 1 || p.Behind != 0 {
		t.Fatalf("plan %+v", p)
	}
	if len(p.Neighbours) != 1 || p.Neighbours[0].Branch != "fleet/a" || !p.Neighbours[0].First {
		t.Fatalf("neighbours %+v: a touches fewer files, so it merges first", p.Neighbours)
	}
	steps := strings.Join(p.Steps(), "\n")
	for _, want := range []string{"wait for fleet/a", "rebase fleet/b onto main", "merge fleet/b into main"} {
		if !strings.Contains(steps, want) {
			t.Errorf("steps missing %q:\n%s", want, steps)
		}
	}
	// A dry run changes nothing.
	if out, _ := git(repo, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("dry run dirtied main: %q", out)
	}
}

// With no commits of our own, every other branch trivially "contains" our
// HEAD; the order must come from the file counts instead.
func TestPlanUncommittedOnly(t *testing.T) {
	_, wts := mergeRepo(t, "a", "b")
	write(t, wts["a"], "code.go", "package code\n\nconst A = 2\n")
	write(t, wts["a"], "a.go", "package a\n")
	run(t, wts["a"], "add", ".")
	run(t, wts["a"], "commit", "-q", "-m", "feat: a")
	write(t, wts["b"], "code.go", "package code\n\nconst A = 3\n") // uncommitted

	p, err := NewPlan(wts["b"])
	if err != nil {
		t.Fatal(err)
	}
	if p.Ahead != 0 || len(p.Neighbours) != 1 {
		t.Fatalf("plan %+v", p)
	}
	n := p.Neighbours[0]
	if n.First || !strings.Contains(n.Why, "fewer touched files") {
		t.Fatalf("neighbour %+v: a touches more files, so we go first", n)
	}
}

// Result files (task-card output, #11) are not an overlap and don't count
// toward the merge order; a real shared file still does.
func TestPlanIgnoresResultFiles(t *testing.T) {
	_, wts := mergeRepo(t, "a", "b")
	write(t, wts["a"], "result.md", "a's result\n")
	write(t, wts["b"], "result.md", "b's result\n")
	write(t, wts["b"], "b.go", "package b\n")
	ign := []string{filepath.Join(wts["a"], "result.md"), filepath.Join(wts["b"], "result.md")}

	p, err := NewPlan(wts["b"])
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Neighbours) != 1 {
		t.Fatalf("without ignore paths the result files overlap: %+v", p.Neighbours)
	}
	if p, err = NewPlan(wts["b"], ign...); err != nil {
		t.Fatal(err)
	}
	if len(p.Neighbours) != 0 || strings.Join(p.Files, ",") != "b.go" {
		t.Fatalf("plan %+v", p)
	}
	ws, err := Others(wts["b"], ign...)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.Path == wts["a"] {
			t.Fatalf("a changes only its result file but is listed: %+v", w)
		}
	}
	write(t, wts["a"], "b.go", "package b // a\n")
	if p, _ = NewPlan(wts["b"], ign...); len(p.Neighbours) != 1 || strings.Join(p.Neighbours[0].Files, ",") != "b.go" {
		t.Fatalf("real overlap: %+v", p.Neighbours)
	}
}

// ADR-223: git merge-tree tells an overlap that merges clean, which no longer
// orders the merge, from one that really conflicts; a file only uncommitted
// on one side, or a merge-tree failure, keeps the file-overlap order.
func TestPlanPredict(t *testing.T) {
	const seed = "package code\n\nconst A = 1\n\n\n\nconst B = 1\n"
	tests := []struct {
		name      string
		a, b      string // code.go in a (committed) and in b
		bDirty    bool   // b leaves its code.go uncommitted
		badHead   bool   // a's head is no commit: merge-tree fails
		clean     bool
		conflicts []string
		step      string
	}{
		{name: "different lines", a: "const A = 2", b: "const B = 2", clean: true, step: "no order with fleet/a"},
		{name: "same line", a: "const A = 2", b: "const A = 3", conflicts: []string{"code.go"}, step: "wait for fleet/a"},
		{name: "uncommitted", a: "const A = 2", b: "const B = 2", bDirty: true, step: "wait for fleet/a"},
		{name: "merge-tree fails", a: "const A = 2", b: "const B = 2", badHead: true, step: "wait for fleet/a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo, wts := mergeRepo(t, "a", "b")
			write(t, repo, "code.go", seed)
			run(t, repo, "commit", "-qam", "seed code")
			for _, n := range []string{"a", "b"} {
				run(t, wts[n], "merge", "-q", "--ff-only", "main")
			}
			write(t, wts["a"], "code.go", strings.Replace(seed, tc.a[:7], tc.a, 1))
			run(t, wts["a"], "commit", "-qam", "feat: a")
			write(t, wts["b"], "code.go", strings.Replace(seed, tc.b[:7], tc.b, 1))
			write(t, wts["b"], "b.go", "package b\n")
			run(t, wts["b"], "add", "b.go")
			if !tc.bDirty {
				run(t, wts["b"], "commit", "-qam", "feat: b")
			}
			p, err := NewPlan(wts["b"])
			if err != nil {
				t.Fatal(err)
			}
			if tc.badHead {
				p.Neighbours[0].head = strings.Repeat("0", 40)
			}
			p.Predict(t.Context(), DefaultRepoConfig().AppendOnly)
			n := p.Neighbours[0]
			if p.Predicted == tc.badHead || n.Clean != tc.clean || n.First == tc.clean || strings.Join(n.Conflicts, ",") != strings.Join(tc.conflicts, ",") {
				t.Fatalf("plan predicted=%v neighbour %+v", p.Predicted, n)
			}
			if steps := strings.Join(p.Steps(), "\n"); !strings.Contains(steps, tc.step) {
				t.Errorf("steps missing %q:\n%s", tc.step, steps)
			}
		})
	}
}

// ADR-223: an overlap only in the append-only docs merges clean without
// asking git; a conflict with main shows on the rebase line.
func TestPlanPredictDocsAndBase(t *testing.T) {
	repo, wts := mergeRepo(t, "a", "b")
	for _, n := range []string{"a", "b"} {
		write(t, wts[n], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from "+n+"\n- base line\n")
		write(t, wts[n], "code.go", "package code\n\nconst A = \""+n+"\"\n")
		run(t, wts[n], "commit", "-qam", "feat: "+n)
	}
	write(t, repo, "code.go", "package code\n\nconst A = \"main\"\n")
	run(t, repo, "commit", "-qam", "main moves")
	run(t, wts["a"], "reset", "-q", "--hard", "HEAD~1")
	write(t, wts["a"], "CHANGELOG.md", "# What's new\n\n## 2026-11-05\n- from a\n- base line\n")
	run(t, wts["a"], "commit", "-qam", "docs: a")

	p, err := NewPlan(wts["b"])
	if err != nil {
		t.Fatal(err)
	}
	p.Predict(t.Context(), DefaultRepoConfig().AppendOnly)
	if len(p.Neighbours) != 1 || !p.Neighbours[0].Clean {
		t.Fatalf("CHANGELOG-only overlap should merge clean: %+v", p.Neighbours)
	}
	if strings.Join(p.Conflicts, ",") != "code.go" {
		t.Fatalf("conflicts with main %q, want code.go", p.Conflicts)
	}
	if steps := strings.Join(p.Steps(), "\n"); !strings.Contains(steps, "behind); git merge-tree: conflicts in code.go") {
		t.Errorf("rebase step:\n%s", steps)
	}
}

// A path Changes quoted can't be matched with merge-tree's raw names, so it
// stays a plain overlap rather than reading as clean.
func TestPredictQuotedPathStaysOverlap(t *testing.T) {
	q := `"\303\270.txt"`
	vs, err := predict(t.Context(), t.TempDir(), "HEAD", map[string]bool{q: true}, []overlapCheck{{head: "x", files: []string{q}}}, nil)
	if err != nil || len(vs[0].clean)+len(vs[0].conflicts) != 0 {
		t.Fatalf("verdict %+v err %v", vs, err)
	}
}

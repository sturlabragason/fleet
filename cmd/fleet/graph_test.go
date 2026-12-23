package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/graph"
)

// fleet graph find says on stderr how far the graph is behind and which files
// in its answer changed since, in the worktree holding -C; stdout stays
// query.mjs's own bytes, and [graph] stale_note = false silences it.
func TestGraphQueryStaleNote(t *testing.T) {
	const reply = `[{"id":"f:edited.go"}, {"id":"s:app/[id].go#0","path":"app/[id].go:3"}, {"id":"f:same.go"}, {"id":"n:cli"}]`
	home := t.TempDir()
	conf := filepath.Join(home, "config.toml")
	t.Setenv("FLEET_HOME", home)
	t.Setenv("FLEET_CONFIG", conf)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	put := func(p, s string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, wt := filepath.Join(base, "repo"), filepath.Join(base, "repo.wt", "a")
	gitT := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	for _, f := range []string{"edited.go", "app/[id].go", "same.go", "other.go"} {
		put(filepath.Join(repo, f), "package x\n", 0o644)
	}
	gitT(repo, "init", "-q", "-b", "main")
	gitT(repo, "add", ".")
	gitT(repo, "commit", "-q", "-m", "seed")
	built := gitT(repo, "rev-parse", "HEAD")

	out := graph.Dir(home, repo)
	put(filepath.Join(out, "graph.json"), "{}", 0o644)
	put(graph.FloorplanQuery(out), reply, 0o644)
	node := filepath.Join(home, "node")
	put(node, "#!/bin/sh\ncat \"$1\"\n", 0o755) // query.mjs is the reply itself
	t.Setenv("FLEET_NODE", node)

	// check runs the query in the worktree and compares both streams.
	check := func(name, commit, want string) {
		t.Helper()
		put(filepath.Join(out, "fleet-graph.json"), `{"root":"`+repo+`","commit":"`+commit+`","schema_version":1}`, 0o644)
		errFile, err := os.Create(filepath.Join(home, "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		defer errFile.Close()
		old := os.Stderr
		os.Stderr = errFile
		defer func() { os.Stderr = old }()
		if got := captureOut(t, func() error { return cmdGraph([]string{"find", "-C", wt, "x"}) }); got != reply {
			t.Errorf("%s: stdout = %q, want the reply unchanged", name, got)
		}
		if got, _ := os.ReadFile(errFile.Name()); string(got) != want {
			t.Errorf("%s: stderr = %q, want %q", name, got, want)
		}
	}

	gitT(repo, "worktree", "add", "-q", "-b", "a", wt)
	check("current", built, "")

	put(filepath.Join(repo, "app/[id].go"), "package y\n", 0o644)
	put(filepath.Join(repo, "other.go"), "package y\n", 0o644)
	gitT(repo, "commit", "-q", "-am", "change")
	gitT(wt, "merge", "-q", "main")
	put(filepath.Join(wt, "edited.go"), "package z\n", 0o644) // uncommitted, only in the worktree
	check("behind", built, "graph is 1 commits behind; run fleet graph\nchanged since then: app/[id].go, edited.go\n")
	check("unknown commit", "abc", "graph age unknown (commit abc unknown); run fleet graph\n")
	check("no commit", "", "graph age unknown (no commit in its stamp); run fleet graph\n")

	put(conf, "[graph]\nstale_note = false\n", 0o644)
	check("off", built, "")
}

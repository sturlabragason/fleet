package rmguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

func TestCheck(t *testing.T) {
	const home, wt = "/home/u", "/home/u/git/app.wt/deploy"
	roots := []string{"/tmp", "/home/u/.cache/tmp", "/tmp/user/1000"}
	glob := []string{"-rf", "/home/u/.cache/tmp/tmp.F68hJR0PgU", "/home/u/.cache/tmp/tmp.xAmDwQEZkl", "/home/u/.cache/tmp/tmp.L49r86OypH"}
	tests := []struct {
		name, cwd, dir string
		args           []string
		deny           bool
	}{
		// 2026-12-13: rm -rf ~/.cache/tmp/tmp.* as the shell expands it.
		{"incident glob", wt, wt, glob, true},
		{"incident glob, not a fleet spawn", wt, "", glob, true},
		{"rm -r across /tmp", wt, wt, []string{"-r", "/tmp/a", "/tmp/b", "/tmp/c"}, true},
		{"nested TMPDIR glob", wt, wt, []string{"-rf", "/tmp/user/1000/a", "/tmp/user/1000/b", "/tmp/user/1000/c"}, true},
		{"nested TMPDIR root", wt, wt, []string{"-rf", "/tmp/user/1000"}, true},
		{"two own mktemp dirs", wt, wt, []string{"-rf", "/tmp/tmp.a", "/home/u/.cache/tmp/tmp.b"}, false},
		{"xargs batch, -R", wt, wt, []string{"-R", "--", "/tmp/a", "/tmp/b", "/home/u/.cache/tmp/b"}, true},
		{"temp root", wt, wt, []string{"-rf", "/home/u/.cache/tmp"}, true},
		{"home", wt, wt, []string{"-rf", "/home/u/"}, true},
		{"relative climb out", wt, wt, []string{"-rf", "../other/src"}, true},
		{"absolute path elsewhere", wt, wt, []string{"--recursive", "/home/u/git/other/apps"}, true},
		{"cd'd elsewhere", "/home/u/git/other", wt, []string{"-fr", "build"}, true},
		{"own mktemp dir", wt, wt, []string{"-rf", "/home/u/.cache/tmp/tmp.F68hJR0PgU"}, false},
		{"files in own mktemp dir", wt, wt, []string{"-rf", "/tmp/tmp.a/x", "/tmp/tmp.a/y"}, false},
		{"worktree build dir", wt, wt, []string{"-rf", "build", wt + "/dist"}, false},
		{"not recursive", wt, wt, []string{"-f", "/home/u/.cache/tmp/tmp.a", "/home/u/.cache/tmp/tmp.b"}, false},
		{"-r after --", wt, wt, []string{"--", "-r"}, false},
		{"outside dir, not a fleet spawn", "/home/u/x", "", []string{"-rf", "/home/u/x/build"}, false},
	}
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	tests = append(tests, struct {
		name, cwd, dir string
		args           []string
		deny           bool
	}{"second repo the agent works in", filepath.Join(repo, "sub"), wt, []string{"-rf", "build", repo + "/dist"}, false})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.args, tt.cwd, tt.dir, home, roots)
			if (err != nil) != tt.deny {
				t.Fatalf("Check(%q) = %v, want deny %v", tt.args, err, tt.deny)
			}
		})
	}
}

// TestShim runs the installed shim: recursive calls reach fleet, the rest the realRm rm.
func TestShim(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	stub := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+name+" \"$@\" >> "+log+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exe, realRm := stub("fleet"), stub("realrm")
	guard := filepath.Join(dir, "guard")
	if err := Install(guard, exe, realRm); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-rf", "x"}, "fleet rm-guard -rf x"},
		{[]string{"-r", "x"}, "fleet rm-guard -r x"},
		{[]string{"-v", "-R", "x"}, "fleet rm-guard -v -R x"},
		{[]string{"--recursive", "x"}, "fleet rm-guard --recursive x"},
		{[]string{"-f", "x"}, "realrm -f x"},
		{[]string{"--", "-r"}, "realrm -- -r"},
		{[]string{"--force", "x"}, "realrm --force x"},
	}
	for _, tt := range tests {
		_ = os.Remove(log)
		if out, err := exec.CommandContext(t.Context(), filepath.Join(guard, Shim), tt.args...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v %s", tt.args, err, out)
		}
		b, _ := os.ReadFile(log)
		if got := strings.TrimSpace(string(b)); got != tt.want {
			t.Errorf("rm %q ran %q, want %q", tt.args, got, tt.want)
		}
	}
	if got := Real(guard+string(os.PathListSeparator)+dir, guard); got != "" {
		t.Errorf("Real found %q in a dir with no rm", got)
	}
}

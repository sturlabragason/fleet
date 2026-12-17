package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// leaseRepos is a repo with a committed a.go and a second worktree "b", and
// a pre-commit hook that runs this test binary as `fleet lease check`.
func leaseRepos(t *testing.T) (a, b string) {
	t.Helper()
	a = t.TempDir()
	b = filepath.Join(t.TempDir(), "b")
	gitT(t, a, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(a, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, a, "add", "a.go")
	gitT(t, a, "commit", "-qm", "a")
	gitT(t, a, "worktree", "add", "-q", "-b", "fleet/b", b)
	hook := "#!/bin/sh\nexec '" + os.Args[0] + "' lease check\n"
	if err := os.WriteFile(filepath.Join(a, ".git", "hooks", "pre-commit"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func gitT(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil && args[0] != "commit" {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out), err
}

// commitB edits a.go in worktree b and commits it through the hook.
func commitB(t *testing.T, b, line string) (string, error) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(b, "a.go"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(line + "\n")
	f.Close()
	gitT(t, b, "add", "a.go")
	return gitT(t, b, "commit", "-qm", line)
}

func leaseConfig(t *testing.T, body string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", cfg)
}

func TestLeaseRefusesAnotherWorktreesCommitUntilItsTTL(t *testing.T) {
	t.Setenv("FLEET_HOME", t.TempDir())
	t.Setenv("TMUX_PANE", "")
	leaseConfig(t, "[leases]\nenabled = true\n")
	a, b := leaseRepos(t)
	t.Cleanup(func() { leaseNow = time.Now })

	if err := cmdLease([]string{"-C", a, filepath.Join(a, "a.go"), "--ttl", "1h"}); err != nil {
		t.Fatalf("A leases a.go: %v", err)
	}
	out, err := commitB(t, b, "// b1")
	if err == nil || !strings.Contains(out, "commit refused") || !strings.Contains(out, "a.go") {
		t.Fatalf("B's commit to A's leased a.go went through or said the wrong thing: err=%v\n%s", err, out)
	}
	if err := cmdLease([]string{"-C", b, filepath.Join(b, "a.go")}); err == nil {
		t.Fatal("B took a lease A holds")
	}
	code, err := touchingWithLeases([]string{"-C", b, "--graph=false", filepath.Join(b, "a.go")})
	if err != nil || code != 1 {
		t.Fatalf("touching a leased file: code %d err %v, want 1", code, err)
	}

	// Past its TTL the lease is free: A's lease, taken 61 minutes ago for an
	// hour, no longer stops B's commit (the hook runs on the real clock), and
	// B can take it.
	if err := cmdLease([]string{"release", "-C", a}); err != nil {
		t.Fatal(err)
	}
	leaseNow = func() time.Time { return time.Now().Add(-61 * time.Minute) }
	if err := cmdLease([]string{"-C", a, "a.go", "--ttl", "1h"}); err != nil {
		t.Fatalf("A leases a.go: %v", err)
	}
	leaseNow = time.Now
	if out, err := commitB(t, b, "// b2"); err != nil {
		t.Fatalf("B's commit after A's lease expired was refused: %v\n%s", err, out)
	}
	if err := cmdLease([]string{"-C", b, filepath.Join(b, "a.go")}); err != nil {
		t.Fatalf("B leases a.go after A's TTL: %v", err)
	}
}

func TestLeaseCheckWarnsOrPassesWhenConfigured(t *testing.T) {
	for _, tc := range []struct{ name, cfg string }{
		{"warn", "[leases]\nenabled = true\nguard = \"warn\"\n"},
		{"off", "[leases]\nenabled = false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FLEET_HOME", t.TempDir())
			t.Setenv("TMUX_PANE", "")
			leaseConfig(t, "[leases]\nenabled = true\n")
			a, b := leaseRepos(t)
			if err := cmdLease([]string{"-C", a, filepath.Join(a, "a.go")}); err != nil {
				t.Fatal(err)
			}
			leaseConfig(t, tc.cfg)
			if out, err := commitB(t, b, "// b"); err != nil {
				t.Fatalf("guard %s refused the commit: %v\n%s", tc.name, err, out)
			}
		})
	}
}

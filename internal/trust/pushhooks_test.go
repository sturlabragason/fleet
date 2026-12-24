package trust

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestPushHooks(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	tests := []struct {
		name    string
		setup   func(t *testing.T, root string) // root holds repo/ and remote.git/
		dir     string                          // relative to root
		command string
		want    []string // hook paths relative to root, remote ones prefixed "remote:"
	}{
		{name: "no push", command: "git status && git log", dir: "repo",
			setup: hook("repo/.git/hooks/pre-push", 0o755)},
		{name: "push without hooks", command: "git push", dir: "repo"},
		{name: "pre-push", command: "git push -u origin main", dir: "repo",
			setup: hook("repo/.git/hooks/pre-push", 0o755), want: []string{"repo/.git/hooks/pre-push"}},
		{name: "not executable", command: "git push", dir: "repo",
			setup: hook("repo/.git/hooks/pre-push", 0o644)},
		{name: "sample ignored", command: "git push", dir: "repo",
			setup: hook("repo/.git/hooks/pre-push.sample", 0o755)},
		{name: "core.hooksPath", command: "git push", dir: "repo",
			setup: func(t *testing.T, root string) {
				t.Helper()
				hook("repo/.githooks/pre-push", 0o755)(t, root)
				hook("repo/.git/hooks/pre-push", 0o755)(t, root)
				git(t, filepath.Join(root, "repo"), "config", "core.hooksPath", ".githooks")
			},
			want: []string{"repo/.githooks/pre-push"}},
		{name: "no-verify skips pre-push only", command: "git push --no-verify", dir: "repo",
			setup: func(t *testing.T, root string) {
				t.Helper()
				hook("repo/.git/hooks/pre-push", 0o755)(t, root)
				hook("repo/.git/hooks/reference-transaction", 0o755)(t, root)
			},
			want: []string{"repo/.git/hooks/reference-transaction"}},
		{name: "cd then push", command: "cd repo && rtk git push", dir: ".",
			setup: hook("repo/.git/hooks/pre-push", 0o755), want: []string{"repo/.git/hooks/pre-push"}},
		{name: "git -C", command: "git -C repo push origin HEAD", dir: ".",
			setup: hook("repo/.git/hooks/pre-push", 0o755), want: []string{"repo/.git/hooks/pre-push"}},
		{name: "local remote", command: "git push origin main", dir: "repo",
			setup: hook("remote.git/hooks/post-receive", 0o755), want: []string{"remote:remote.git/hooks/post-receive"}},
		{name: "redirects are not the remote", command: "git push 2>&1 | tail; git push origin main >log 2>/dev/null; git push &> /dev/null", dir: "repo",
			setup: hook("remote.git/hooks/post-receive", 0o755),
			want:  []string{"remote:remote.git/hooks/post-receive", "remote:remote.git/hooks/post-receive", "remote:remote.git/hooks/post-receive"}},
		{name: "digits ending the remote stay on it", command: "git push ../r2>/dev/null", dir: "repo",
			setup: func(t *testing.T, root string) {
				t.Helper()
				git(t, root, "init", "-q", "--bare", "r2")
				hook("r2/hooks/post-receive", 0o755)(t, root)
			},
			want: []string{"remote:r2/hooks/post-receive"}},
		{name: "-c core.hooksPath", command: "git -c core.hooksPath=x push", dir: "repo",
			setup: hook("repo/x/pre-push", 0o755), want: []string{"repo/x/pre-push"}},
		{name: "cd ~ and pushd", command: "cd ~ && pushd repo && git push", dir: "remote.git",
			setup: hook("repo/.git/hooks/pre-push", 0o755), want: []string{"repo/.git/hooks/pre-push"}},
		{name: "--git-dir with a space", command: "git --git-dir repo/.git push", dir: ".",
			setup: hook("repo/.git/hooks/pre-push", 0o755), want: []string{"repo/.git/hooks/pre-push"}},
		{name: "default push remote", command: "git push", dir: "repo",
			setup: func(t *testing.T, root string) {
				t.Helper()
				repo := filepath.Join(root, "repo")
				git(t, root, "init", "-q", "--bare", "other.git")
				hook("other.git/hooks/post-receive", 0o755)(t, root)
				git(t, repo, "remote", "add", "up", filepath.Join(root, "other.git"))
				git(t, repo, "config", "remote.pushDefault", "up")
				git(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x")
			},
			want: []string{"remote:other.git/hooks/post-receive"}},
		{name: "network remote has no local hooks", command: "git push git@example.com:o/r.git", dir: "repo",
			setup: hook("remote.git/hooks/post-receive", 0o755)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			git(t, root, "init", "-q", "--bare", "remote.git")
			git(t, root, "init", "-q", "repo")
			git(t, filepath.Join(root, "repo"), "remote", "add", "origin", filepath.Join(root, "remote.git"))
			if tc.setup != nil {
				tc.setup(t, root)
			}
			var got []string
			for _, h := range PushHooks(t.Context(), filepath.Join(root, tc.dir), tc.command) {
				rel, _ := filepath.Rel(root, h.Path)
				if h.Remote {
					rel = "remote:" + rel
				}
				got = append(got, filepath.ToSlash(rel))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("PushHooks(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}

func hook(rel string, mode os.FileMode) func(*testing.T, string) {
	return func(t *testing.T, root string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

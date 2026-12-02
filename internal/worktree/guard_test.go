package worktree

import (
	"strings"
	"testing"
)

func TestGitWrites(t *testing.T) {
	for _, c := range []struct {
		args string
		want bool
	}{
		{"worktree add -b fleet/a1 ../x HEAD", true},
		{"worktree list --porcelain", false},
		{"branch -D fleet/a1", true},
		{"branch --force fleet/a1 abc", true},
		{"branch --list fleet/*", false},
		{"symbolic-ref --quiet --short HEAD", false},
		{"symbolic-ref HEAD refs/heads/x", true},
		{"-c core.hooksPath=/dev/null commit -m x", true},
		{"rev-parse --show-toplevel", false},
		{"update-ref -d refs/x", true},
		{"fetch --quiet origin", true},
		{"config --get remote.origin.url", false},
		{"remote get-url --push origin", false},
		{"merge --ff-only x", true},
		{"merge-base --is-ancestor a b", false},
		{"patch-id --stable", false},
	} {
		if got := writes(strings.Fields(c.args)); got != c.want {
			t.Errorf("writes(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

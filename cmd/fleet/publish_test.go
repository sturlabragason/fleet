package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
)

// ADR-276: a push grant pushes local main to origin; a release grant runs
// the repo's release command in the main checkout and reports its last line.
func TestPublish(t *testing.T) {
	for _, tc := range []struct {
		name, grant, release, says string
		pushed                     bool
	}{
		{"push", fleet.PublishPush, "", "pushed main at", true},
		{"release, no command", fleet.PublishRelease, "", "names no release command", true},
		{"release command", fleet.PublishRelease, `echo noise; echo "released v9 by $FLEET_AGENT"`, "released v9 by w", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, dir := t.TempDir(), t.TempDir()
			gitIn(t, remote, "init", "-q", "--bare", "-b", "main")
			gitIn(t, dir, "init", "-q", "-b", "main")
			gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
			gitIn(t, dir, "remote", "add", "origin", remote)
			if tc.release != "" {
				os.MkdirAll(filepath.Join(dir, ".fleet"), 0o755)
				os.WriteFile(filepath.Join(dir, ".fleet", "repo.toml"), []byte("release = '"+tc.release+"'\n"), 0o644)
			}
			text, err := publish(t.Context(), "w", dir, tc.grant)
			if err != nil || !strings.Contains(text, tc.says) {
				t.Fatalf("text %q err %v, want %q", text, err, tc.says)
			}
			got := gitIn(t, dir, "ls-remote", "origin", "refs/heads/main")
			if pushed := got != ""; pushed != tc.pushed {
				t.Fatalf("origin main %q, pushed %v want %v", got, pushed, tc.pushed)
			}
		})
	}
}

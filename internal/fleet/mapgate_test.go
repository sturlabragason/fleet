package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// #76: the code-map gate counts only source files, and only the agent's own:
// commits pulled in from main after spawn drop out.
func TestCodeChanged(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mine  []string
		other bool // main moves after spawn and the branch rebases onto it
		want  []string
	}{
		{"own code", []string{"a.go"}, false, []string{"a.go"}},
		{"diagram, data and docs", []string{"arch.drawio", "arch.png", "hours.csv", "x.json", "notes.md"}, false, nil},
		{"main pulled in, nothing of mine", nil, true, nil},
		{"main pulled in, own code", []string{"a.go"}, true, []string{"a.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := repo(t)
			base := revParse(t, dir, "HEAD")
			git(t, dir, "checkout", "-q", "-b", "fleet/w")
			for _, f := range tc.mine {
				os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
			}
			if len(tc.mine) > 0 {
				git(t, dir, "add", ".")
				git(t, dir, "commit", "-q", "-m", "mine")
			}
			if tc.other {
				git(t, dir, "checkout", "-q", "main")
				os.WriteFile(filepath.Join(dir, "theirs.go"), []byte("x"), 0o644)
				git(t, dir, "add", "theirs.go")
				git(t, dir, "commit", "-q", "-m", "theirs")
				git(t, dir, "checkout", "-q", "fleet/w")
				git(t, dir, "rebase", "-q", "main")
			}
			if got := codeChanged(t.Context(), dir, base); !slices.Equal(got, tc.want) {
				t.Fatalf("codeChanged = %v, want %v", got, tc.want)
			}
		})
	}
}

func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	b, err := exec.Command("git", "-C", dir, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

package tools

import (
	"os/exec"
	"strings"
	"testing"
)

// The commands before the exec run in order, a failing one does not stop
// the tool, and quoting survives the shell.
func TestShellCommandAfter(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	cmd := ShellCommandAfter([][]string{{"false"}, {"printf", "%s|", "it's one"}}, []string{"printf", "%s", "a b"})
	if !strings.HasPrefix(cmd, "bash -lc ") {
		t.Fatalf("cmd = %s", cmd)
	}
	out, err := exec.CommandContext(t.Context(), "bash", "-c", cmd).Output()
	if err != nil {
		t.Fatal(err)
	}
	// A login shell's profile may print first (terminal integration codes).
	if got := string(out); !strings.HasSuffix(got, "it's one|a b") {
		t.Errorf("output = %q", got)
	}
}

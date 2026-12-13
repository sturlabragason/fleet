package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// run-shell -b paints any output in view-mode over the current pane, which
// hid an agent's wall tile, so the close command prints nothing, and a
// failure stays quiet too.
func TestCloseShellIsSilent(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	t.Setenv("HOME", t.TempDir())
	d := t.TempDir()
	for _, tt := range []struct{ name, script string }{
		{"closed", "#!/bin/sh\necho side pane \"$3\" closed\n"},
		{"failed", "#!/bin/sh\necho boom >&2\nexit 1\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			exe := filepath.Join(d, tt.name)
			if err := os.WriteFile(exe, []byte(tt.script), 0o755); err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(t.Context(), "sh", "-c", closeShell(exe, "pomodoro")).CombinedOutput()
			if err != nil || len(out) != 0 {
				t.Errorf("closeShell ran with %v and printed %q, want silence", err, out)
			}
		})
	}
}

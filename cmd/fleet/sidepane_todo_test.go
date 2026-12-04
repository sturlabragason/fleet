package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The popup's command survives sh as tmux runs it, and its script spawns
// with what the user typed, each argument whole, quotes and $ included.
func TestTodoSpawnPopup(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	d := t.TempDir()
	exe := filepath.Join(d, "fleet")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s|' \"$@\" > \"$(dirname \"$0\")/out\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := todoSpawnPopup(exe, "fix it's $HOME #1", "todo-0123", "prof", "/tmp")
	c := exec.CommandContext(t.Context(), "sh", "-c", a[len(a)-1])
	c.Stdin = strings.NewReader("fix it's $HOME #1\ntodo-0123 prof /tmp\n") // no tty: no readline prefill, so type them
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(d, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "spawn|todo-0123|prof|/tmp|fix it's $HOME #1|"; string(got) != want {
		t.Errorf("spawned %q, want %q", got, want)
	}
}

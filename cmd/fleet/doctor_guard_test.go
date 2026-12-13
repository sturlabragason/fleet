package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/browser"
	"github.com/sturlabragason/fleet/internal/rmguard"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestCheckGuard(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(user, ".claude-w", "settings.json"), `{"hooks":{"PreToolUse":[{"command":"~/.claude/hooks/bash-guard.sh"}]}}`)
	write(filepath.Join(user, ".copilot", "hooks", "bash-guard.json"), `{"bash":"/x/bash-guard.sh"}`)
	profiles := map[string]tools.Profile{
		"claude-w":       {Patterns: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "$HOME/.claude-w"}},
		"claude-bare":    {Patterns: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": "$HOME/.claude-other"}},
		"copilot-fusion": {Patterns: "copilot"},
		"agy":            {Patterns: "agy"},
		"vibe":           {Patterns: "vibe"},
		"fake":           {Patterns: "fake"},
	}
	c, _ := checkGuard(home, user, profiles)
	if c.Level != levelWarn || !strings.Contains(c.Detail, "rm shim missing") {
		t.Fatalf("no shim: %+v", c)
	}
	write(filepath.Join(browser.Dir(home), rmguard.Shim), "#!/bin/sh\n")
	c, _ = checkGuard(home, user, profiles)
	if want := "no bash-guard hook on agy, claude-bare, vibe;"; c.Level != levelInfo || !strings.Contains(c.Detail, want) {
		t.Fatalf("got %+v, want %q", c, want)
	}
}

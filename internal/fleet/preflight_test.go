package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSpawnPreflight: [spawn] preflight gates every spawn, in the dir the
// agent starts in; unset is no gate.
func TestSpawnPreflight(t *testing.T) {
	tests := []struct {
		name, line string
		refused    string // substring of the error; "" = the spawn starts
	}{
		{"unset", "", ""},
		{"empty", `preflight = ""`, ""},
		{"passes", `preflight = "true"`, ""},
		{"runs in the spawn dir", `preflight = "test -f marker"`, ""},
		{"refuses", `preflight = "echo untrusted hook >&2; false"`, "untrusted hook"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := queueFleet(t, 4)
			cfg := os.Getenv("FLEET_CONFIG")
			old, err := os.ReadFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg, fmt.Appendf(old, "[spawn]\n%s\n", tt.line), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("p%d", i)
			a, err := f.Spawn(name, "cat", dir, "")
			if tt.refused == "" {
				if err != nil || a == nil {
					t.Fatalf("Spawn = %v, %v; want started", a, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.refused) || !strings.Contains(err.Error(), "no agent was started") {
				t.Fatalf("Spawn err = %v; want a refusal with %q", err, tt.refused)
			}
			if _, on := f.Store.Load().Agents[name]; on {
				t.Error("a refused spawn left an entry on the board")
			}
		})
	}
}

// TestSpawnWrap: [spawn] wrap prefixes the agent's command when wrap_when
// exits 0 in its dir (always when wrap_when is unset), leaves it as is on
// exit 1, and refuses the spawn on any other failure (ADR-341).
func TestSpawnWrap(t *testing.T) {
	tests := []struct {
		name, lines string
		wrapped     bool
		refused     string
		before      bool // the agent ran wrapped before (its marker is there)
	}{
		{"unset", "", false, "", false},
		{"wrap only", `wrap = "WRAP"`, true, "", false},
		{"when passes in the spawn dir", "wrap = \"WRAP\"\nwrap_when = \"test -f marker\"", true, "", false},
		{"when exits 1", "wrap = \"WRAP\"\nwrap_when = \"exit 1\"", false, "", false},
		{"when fails otherwise", "wrap = \"WRAP\"\nwrap_when = \"echo broken check >&2; exit 3\"", false, "broken check", false},
		{"when without wrap", `wrap_when = "true"`, false, "", false},
		{"once wrapped stays wrapped", "wrap = \"WRAP\"\nwrap_when = \"exit 1\"", true, "", true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := queueFleet(t, 4)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			name := fmt.Sprintf("w%d", i)
			if tt.before {
				if err := os.MkdirAll(filepath.Dir(wrapMarker(name)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(wrapMarker(name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			script := filepath.Join(t.TempDir(), "wrap.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nexec \"$@\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			cfg := os.Getenv("FLEET_CONFIG")
			old, err := os.ReadFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.ReplaceAll(tt.lines, "WRAP", script)
			if err := os.WriteFile(cfg, fmt.Appendf(old, "[spawn]\n%s\n", lines), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			a, err := f.Spawn(name, "cat", dir, "")
			if tt.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tt.refused) || !strings.Contains(err.Error(), "no agent was started") {
					t.Fatalf("Spawn err = %v; want a refusal with %q", err, tt.refused)
				}
				if _, on := f.Store.Load().Agents[name]; on {
					t.Error("a refused spawn left an entry on the board")
				}
				return
			}
			if err != nil || a == nil {
				t.Fatalf("Spawn = %v, %v; want started", a, err)
			}
			cmd, err := f.T.Run("display-message", "-p", "-t", a.PaneID, "#{pane_start_command}")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(cmd, script); got != tt.wrapped {
				t.Errorf("wrapped = %v, want %v; start command %q", got, tt.wrapped, cmd)
			}
			if exists(wrapMarker(name)) != tt.wrapped {
				t.Errorf("wrap marker there = %v, want %v", !tt.wrapped, tt.wrapped)
			}
			if err := f.Close(name); err != nil {
				t.Fatal(err)
			}
			if exists(wrapMarker(name)) {
				t.Error("close left the wrap marker, so a new agent of that name would start wrapped")
			}
		})
	}
}

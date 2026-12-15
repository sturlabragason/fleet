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

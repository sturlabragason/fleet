package prefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadAutoBurst(t *testing.T) {
	for _, tc := range []struct {
		name, conf string
		on         bool
		gap        time.Duration
	}{
		{"no file", "", true, DefaultAutoBurstGap},
		{"off", "[defaults]\nauto_burst = false\n", false, DefaultAutoBurstGap},
		{"gap", "[defaults]\nauto_burst_gap = \"45m\"\n", true, 45 * time.Minute},
		{"bad gap keeps the default", "[defaults]\nauto_burst_gap = \"soon\"\n", true, DefaultAutoBurstGap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if tc.conf != "" {
				if err := os.WriteFile(path, []byte(tc.conf), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("FLEET_CONFIG", path)
			on, gap, err := LoadAutoBurst()
			if err != nil || on != tc.on || gap != tc.gap {
				t.Errorf("LoadAutoBurst = %v, %v, %v; want %v, %v", on, gap, err, tc.on, tc.gap)
			}
		})
	}
}

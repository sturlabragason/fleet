package recall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestCassEnvLoadGate(t *testing.T) {
	n := float64(runtime.NumCPU())
	for _, tc := range []struct {
		name    string
		loadavg string
		off     bool
	}{
		{"idle", fmt.Sprintf("%.2f 1.00 1.00 1/100 1\n", n/4), false},
		{"loaded", fmt.Sprintf("%.2f 1.00 1.00 1/100 1\n", n), true},
		{"garbage", "x\n", false},
		{"missing", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "loadavg")
			if tc.loadavg != "" {
				if err := os.WriteFile(p, []byte(tc.loadavg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			old := loadavgPath
			loadavgPath = p
			t.Cleanup(func() { loadavgPath = old })
			env := cassEnv()
			if got := slices.Contains(env, "CASS_AUTO_REFRESH=0"); got != tc.off {
				t.Errorf("auto refresh off = %v, want %v", got, tc.off)
			}
			if !slices.Contains(env, "CASS_BACKGROUND_NICE=19") {
				t.Errorf("throttle missing from %v", env)
			}
		})
	}
}

func TestLockIndexOneAtATime(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	unlock, err := lockIndex()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockIndex(); !errors.Is(err, ErrCassBusy) {
		t.Fatalf("second lock: %v, want ErrCassBusy", err)
	}
	unlock()
	again, err := lockIndex()
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}

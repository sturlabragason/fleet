package recall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/sysx"
)

// cassThrottle caps every cass process fleet starts and any
// `cass index --background` catch-up a cass read spawns, which inherits
// this env: nice 19, ionice idle, two workers, and a rescan at most every
// 30 minutes instead of cass's default five.
var cassThrottle = []string{
	"CASS_BACKGROUND_NICE=19",
	"CASS_BACKGROUND_IONICE_CLASS=3",
	"CASS_RESPONSIVENESS_MAX_WORKERS=2",
	"CASS_TANTIVY_REBUILD_WORKERS=2",
	"CASS_TANTIVY_REBUILD_PAGE_PREP_WORKERS=2",
	"CASS_TANTIVY_MAX_WRITER_THREADS=1",
	"CASS_SEMANTIC_MAX_BACKFILL_THREADS=1",
	"RAYON_NUM_THREADS=2",
	"CASS_AUTO_REFRESH_COOLDOWN_SECS=1800",
	"CASS_AUTO_REFRESH_SOURCE_SCAN_SECS=1800",
}

// ErrCassBusy is returned by Refresh when another index run holds the
// lock or the machine is too loaded to start one.
var ErrCassBusy = errors.New("cass index skipped")

// loadavgPath is /proc/loadavg; tests point it at a fixture.
var loadavgPath = "/proc/loadavg"

// busy reports whether the 1-minute load is above half the CPUs. Without
// /proc/loadavg it says no, so other systems keep working.
func busy() bool {
	b, err := os.ReadFile(loadavgPath)
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return false
	}
	l, err := strconv.ParseFloat(f[0], 64)
	return err == nil && l > float64(runtime.NumCPU())/2
}

// cassEnv is the env for one cass call: the throttle, and no
// read-triggered index at all while the machine is busy.
func cassEnv() []string {
	env := append([]string(nil), cassThrottle...)
	if busy() {
		env = append(env, "CASS_AUTO_REFRESH=0")
	}
	return env
}

// lockIndex takes a non-blocking lock so fleet runs one cass index at a
// time; the returned func releases it.
func lockIndex() (func(), error) {
	p := filepath.Join(os.TempDir(), fmt.Sprintf("fleet-cass-index-%d.lock", os.Getuid()))
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open cass index lock: %w", err)
	}
	if err := sysx.Flock(f, sysx.LockEx|sysx.LockNB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: another cass index is running", ErrCassBusy)
	}
	return func() { _ = f.Close() }, nil
}

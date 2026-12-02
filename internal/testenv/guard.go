package testenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// HomeEnv holds the real home dir of a test run and TripsEnv the file
// Refuse logs to. Main sets both; every child (a built fleet binary, a tmux
// pane) inherits them, so the guard holds there too.
const (
	HomeEnv  = "FLEET_TEST_REAL_HOME"
	TripsEnv = "FLEET_TEST_TRIPS"
)

// ErrRealPath is what Refuse returns for a path a test must not touch.
var ErrRealPath = errors.New("a test touched a real path outside its temp dir")

// Refuse returns ErrRealPath, and logs it for Main to fail the run, when a
// test run is about to do what to path in the real home dir: the user's
// repos, tools and state. A path under the temp dir is a test's own. It is a
// no-op outside tests. The seams that write a repo or run a user tool
// (internal/worktree's git, internal/companion) call it.
func Refuse(what, path string) error {
	home := os.Getenv(HomeEnv)
	if home == "" || !guarded(home, os.TempDir(), path) {
		return nil
	}
	if f, err := os.OpenFile(os.Getenv(TripsEnv), os.O_APPEND|os.O_WRONLY, 0); err == nil {
		fmt.Fprintf(f, "%s: %s\n", what, path)
		_ = f.Close() // best effort: the error below still fails the caller
	}
	return fmt.Errorf("%s %s: %w", what, path, ErrRealPath)
}

// guarded says path is in home and not in tmp, comparing both the path as
// given and with symlinks resolved (macOS's /var is /private/var).
func guarded(home, tmp, path string) bool {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	in := func(root string) bool {
		for _, r := range variants(root) {
			for _, p := range variants(path) {
				if rel, err := filepath.Rel(r, p); err == nil && filepath.IsLocal(rel) {
					return true
				}
			}
		}
		return false
	}
	return in(home) && !in(tmp)
}

func variants(p string) []string {
	if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
		return []string{p, r}
	}
	return []string{p}
}

// startGuard sets the guard's environment for a run and returns a func
// that reports what was refused. A nested run (a test binary run by a test)
// keeps the outer run's real home: its own HOME is a temp dir by then.
func startGuard() (report func() []string) {
	if os.Getenv(HomeEnv) == "" {
		if home, err := os.UserHomeDir(); err == nil {
			os.Setenv(HomeEnv, home)
		}
	}
	f, err := os.CreateTemp("", "fleet-test-trips-*")
	if err != nil {
		return func() []string { return nil }
	}
	_ = f.Close() // Refuse reopens it per trip
	os.Setenv(TripsEnv, f.Name())
	return func() []string {
		b, _ := os.ReadFile(f.Name())
		_ = os.Remove(f.Name())
		var trips []string
		for l := range strings.Lines(string(b)) {
			if l = strings.TrimSpace(l); l != "" {
				trips = append(trips, l)
			}
		}
		return trips
	}
}

// LazyDir returns a func that makes one temp dir on its first call and
// returns it from then on, and a cleanup that removes it if it was made. A
// package points its default work dir at it, so code that falls back to the
// process's dir (the package dir, in the checkout) gets a temp dir instead.
// It is lazy because Main may re-exec the binary before any test runs.
func LazyDir() (dir func() (string, error), cleanup func()) {
	var (
		once sync.Once
		d    string
		err  error
	)
	dir = func() (string, error) {
		once.Do(func() { d, err = os.MkdirTemp("", "fleet-test-dir-*") })
		return d, err
	}
	cleanup = func() {
		once.Do(func() {}) // nothing made yet: make nothing later either
		if d != "" {
			_ = os.RemoveAll(d) // a temp dir of this run; leftovers are the OS's
		}
	}
	return dir, cleanup
}

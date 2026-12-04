// Package selfexe gives the path fleet uses when it runs or writes down its
// own binary (hooks, MCP configs, browser-guard shims, timers, re-execs).
package selfexe

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Path is the stable fleet binary. A fleet started from a temporary build
// (an upgrade's build dir, a `go run`) or one whose binary was replaced on
// disk would otherwise write a path that stops existing (ADR-293); then the
// fleet on PATH is used instead. A test binary keeps its own path.
func Path() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err //nolint:wrapcheck // os.Executable's error names the cause
	}
	return pick(exe, os.TempDir(), exec.LookPath), nil
}

func pick(exe, tmp string, look func(string) (string, error)) string {
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if strings.HasSuffix(exe, ".test") || stable(exe, tmp) {
		return exe
	}
	if p, err := look("fleet"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil && stable(r, tmp) {
			return r
		}
	}
	return exe
}

// stable: the file exists and is not under the temp dir.
func stable(p, tmp string) bool {
	if _, err := os.Stat(p); err != nil {
		return false
	}
	if tmp, err := filepath.EvalSymlinks(tmp); err == nil {
		if rel, err := filepath.Rel(tmp, p); err == nil && !strings.HasPrefix(rel, "..") {
			return false
		}
	}
	return true
}

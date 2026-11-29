// Package fsx replaces files atomically. Many fleet processes (one MCP
// server per agent, the watcher, the TUI, hooks) write the same state files,
// so each write gets its own temp file in the target's directory and a
// rename puts it in place: a reader sees the old file or the new one, never
// another writer's half-written temp.
package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WriteFile replaces path with data, created with perm (before umask) like
// os.WriteFile. The temp file is removed on any error.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return write(path, data, perm, false)
}

// WriteFileSync is WriteFile that also fsyncs the temp file before the
// rename and the directory after it, so the new file survives a power loss.
func WriteFileSync(path string, data []byte, perm os.FileMode) error {
	return write(path, data, perm, true)
}

func write(path string, data []byte, perm os.FileMode, sync bool) error {
	f, err := createTemp(path, perm)
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := fill(f, data, sync); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if sync {
		syncDir(filepath.Dir(path))
	}
	sweep(path)
	return nil
}

// staleAge is how old a temp file must be before sweep removes it; a live
// writer holds its temp for milliseconds.
const staleAge = time.Minute

// sweep removes path's temp files left by writers killed before their
// rename, which no later write would otherwise reuse.
func sweep(path string) {
	dir, prefix := filepath.Dir(path), filepath.Base(path)+"."
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(n, prefix) || !strings.HasSuffix(n, ".tmp") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > staleAge {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}

// createTemp is os.CreateTemp(dir, base+".*.tmp") but with perm instead of
// 0600, so the umask applies as it does for os.WriteFile.
func createTemp(path string, perm os.FileMode) (*os.File, error) {
	for range 10000 {
		name := path + "." + strconv.FormatUint(rand.Uint64(), 36) + ".tmp"
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("create temp for %s: %w", path, err)
		}
		return f, nil
	}
	return nil, fmt.Errorf("create temp for %s: %w", path, fs.ErrExist)
}

func fill(f *os.File, data []byte, sync bool) error {
	_, err := f.Write(data)
	if err == nil && sync {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncDir is best effort: the rename already happened, and some systems
// cannot sync a directory.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

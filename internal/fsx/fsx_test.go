package fsx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  string
		sync bool
		perm os.FileMode
	}{
		{"new file", "", false, 0o644},
		{"replace", "old contents", false, 0o600},
		{"synced", "old", true, 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "state.json")
			if tc.old != "" {
				if err := os.WriteFile(p, []byte(tc.old), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			write := WriteFile
			if tc.sync {
				write = WriteFileSync
			}
			if err := write(p, []byte("new"), tc.perm); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(p); string(b) != "new" {
				t.Fatalf("contents %q", b)
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got&^tc.perm != 0 {
				t.Fatalf("perm %v exceeds %v", got, tc.perm)
			}
			assertNoTemps(t, dir)
		})
	}
}

// A failed write leaves no temp file and the old file untouched.
func TestWriteFileErrorCleansUp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sub")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Renaming a file over a non-empty directory fails.
	if err := WriteFile(target, []byte("data"), 0o644); err == nil {
		t.Fatal("rename over a directory succeeded")
	}
	assertNoTemps(t, dir)
	if err := WriteFile(filepath.Join(dir, "missing", "f"), nil, 0o644); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}

// Concurrent writers of one file each use their own temp, so the file
// always ends up as exactly one writer's full payload.
func TestWriteFileConcurrent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "board.json")
	const writers, rounds = 8, 50
	payload := func(w int) []byte { return []byte(strings.Repeat(fmt.Sprint(w), 64<<10)) }
	var wg sync.WaitGroup
	errs := make(chan error, writers*rounds)
	for w := range writers {
		wg.Go(func() {
			for range rounds {
				if err := WriteFile(p, payload(w), 0o644); err != nil {
					errs <- err
					continue
				}
				b, err := os.ReadFile(p)
				if err != nil {
					errs <- err
					continue
				}
				if len(b) != 64<<10 || strings.Count(string(b), string(b[:1])) != len(b) {
					errs <- fmt.Errorf("torn file: %d bytes", len(b))
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	assertNoTemps(t, dir)
}

// A temp file older than staleAge, left by a killed writer, is removed by
// the next write; a fresh one, maybe another writer's, is kept.
func TestWriteFileSweepsStaleTemps(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	stale, fresh := p+".old.tmp", p+".new.tmp"
	for _, f := range []string{stale, fresh} {
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * staleAge)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp kept: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh temp removed: %v", err)
	}
}

func assertNoTemps(t *testing.T, dir string) {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(m) > 0 {
		t.Fatalf("temp files left: %v", m)
	}
}

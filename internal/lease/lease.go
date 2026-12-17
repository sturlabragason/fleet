// Package lease keeps declared file leases: a worktree says it is about to
// edit a file, for a while, before the edit, so another worktree of the same
// repo sees it in `fleet touching` and its pre-commit check refuses to commit
// that file (DESIGN.md §4, ADR-348). Leases live in ~/.fleet/leases.json under
// leases.lock (flock + atomic rename, like internal/adr). A lease is free once
// its TTL passes; nothing has to release it.
package lease

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Lease is one file held by one worktree until Until.
type Lease struct {
	Repo     string    `json:"repo"`             // the repo's git common dir, absolute
	Path     string    `json:"path"`             // repo-relative, slash-separated
	Worktree string    `json:"worktree"`         // top-level dir of the holder's worktree
	Holder   string    `json:"holder,omitempty"` // agent name or branch, for people
	Until    time.Time `json:"until"`
}

// Live reports whether the lease still holds at now.
func (l Lease) Live(now time.Time) bool { return now.Before(l.Until) }

type file struct {
	Leases []Lease `json:"leases"`
}

// ErrHeld says another worktree holds a live lease on a file asked for.
var ErrHeld = errors.New("leased by another worktree")

// Store reads and writes leases.json under a directory (normally ~/.fleet).
type Store struct{ Dir string }

// NewStore returns a store rooted at dir.
func NewStore(dir string) *Store { return &Store{Dir: dir} }

func (s *Store) path() string { return filepath.Join(s.Dir, "leases.json") }

var errBroken = errors.New("leases.json does not parse")

func (s *Store) load() (*file, error) {
	data, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return &file{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read leases: %w", err)
	}
	f := &file{}
	if err := json.Unmarshal(data, f); err != nil {
		return &file{}, errBroken
	}
	return f, nil
}

// update runs fn on the leases under an exclusive lock, drops expired ones and
// saves the result.
func (s *Store) update(now time.Time, fn func(*file) error) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return fmt.Errorf("lease dir: %w", err)
	}
	lf, err := os.OpenFile(filepath.Join(s.Dir, "leases.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("lease lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("lease lock: %w", err)
	}
	defer sysx.Unlock(lf)
	f, err := s.load()
	if errors.Is(err, errBroken) {
		logx.For("lease").Error("broken leases.json, moved to leases.json.broken, starting empty", "path", s.path())
		_ = os.Rename(s.path(), s.path()+".broken")
	} else if err != nil {
		return err
	}
	f.Leases = slices.DeleteFunc(f.Leases, func(l Lease) bool { return !l.Live(now) })
	if err := fn(f); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(f, "", "  ")
	if err := fsx.WriteFile(s.path(), data, 0o644); err != nil {
		return fmt.Errorf("write leases: %w", err)
	}
	return nil
}

// Take leases paths in repo to worktree until now+ttl. A path the same
// worktree holds is renewed. When another worktree holds any of them, nothing
// is taken and the error wraps ErrHeld and names the holders.
func (s *Store) Take(repo, worktree, holder string, paths []string, ttl time.Duration, now time.Time) error {
	return s.update(now, func(f *file) error {
		if held := Conflicts(f.Leases, repo, worktree, paths, now); len(held) > 0 {
			return fmt.Errorf("%w: %s", ErrHeld, Describe(held))
		}
		f.Leases = slices.DeleteFunc(f.Leases, func(l Lease) bool {
			return l.Repo == repo && l.Worktree == worktree && slices.Contains(paths, l.Path)
		})
		for _, p := range paths {
			f.Leases = append(f.Leases, Lease{Repo: repo, Path: p, Worktree: worktree, Holder: holder, Until: now.Add(ttl)})
		}
		return nil
	})
}

// Release drops worktree's leases on paths in repo, or all of them when paths
// is empty, and returns how many it dropped.
func (s *Store) Release(repo, worktree string, paths []string, now time.Time) (int, error) {
	n := 0
	err := s.update(now, func(f *file) error {
		before := len(f.Leases)
		f.Leases = slices.DeleteFunc(f.Leases, func(l Lease) bool {
			return l.Repo == repo && l.Worktree == worktree && (len(paths) == 0 || slices.Contains(paths, l.Path))
		})
		n = before - len(f.Leases)
		return nil
	})
	return n, err
}

// List is the live leases in repo ("" = every repo). It reads without the
// lock: writes are atomic renames, so a read sees a whole file.
func (s *Store) List(repo string, now time.Time) ([]Lease, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []Lease
	for _, l := range f.Leases {
		if l.Live(now) && (repo == "" || l.Repo == repo) {
			out = append(out, l)
		}
	}
	return out, nil
}

// Conflicts is the live leases in repo on any of paths held by a worktree
// other than worktree.
func Conflicts(ls []Lease, repo, worktree string, paths []string, now time.Time) []Lease {
	var out []Lease
	for _, l := range ls {
		if l.Live(now) && l.Repo == repo && l.Worktree != worktree && slices.Contains(paths, l.Path) {
			out = append(out, l)
		}
	}
	return out
}

// Describe is "path (holder, until 15:04)" for each lease, comma-separated.
func Describe(ls []Lease) string {
	parts := make([]string, 0, len(ls))
	for _, l := range ls {
		who := l.Holder
		if who == "" {
			who = l.Worktree
		}
		parts = append(parts, fmt.Sprintf("%s (%s, until %s)", l.Path, who, l.Until.Local().Format("15:04")))
	}
	return strings.Join(parts, ", ")
}

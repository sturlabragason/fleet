package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Store reads and writes the board under a directory.
type Store struct{ Dir string }

// NewStore returns a store rooted at dir.
func NewStore(dir string) *Store { return &Store{Dir: dir} }

func (s *Store) path() string { return filepath.Join(s.Dir, "board.json") }

// Load reads the board for reading. A board.json that cannot be read or
// parsed is logged, kept aside and read as empty; Update refuses to write
// over it (ADR-113).
func (s *Store) Load() *Board {
	b, _, _ := s.load()
	return b
}

// Check reports why board.json or closed.json cannot be used, nil when
// both read fine (fleet doctor).
func (s *Store) Check() error {
	_, err := s.LoadChecked()
	return err
}

// LoadChecked is Load with the closed records read, or the error that makes
// either file untrustworthy, for a caller that must not mistake a broken file
// for "no agents" (retention deleting a resumable agent's files).
func (s *Store) LoadChecked() (*Board, error) {
	b, _, err := s.load()
	if err != nil {
		return nil, err
	}
	if b.closedSet(); b.closedErr != nil {
		return nil, b.closedErr
	}
	return b, nil
}

// load is Load plus the bytes it read, so Update can tell a no-op, and the
// error that makes Update refuse to write.
func (s *Store) load() (*Board, []byte, error) {
	b := &Board{Agents: map[string]*Agent{}, store: s}
	data, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil, nil
	}
	if err != nil {
		logx.For("board").Error("cannot read board.json", "err", err)
		return b, nil, fmt.Errorf("read board.json: %w", err)
	}
	if err := json.Unmarshal(data, b); err != nil {
		return &Board{Agents: map[string]*Agent{}, store: s}, nil, s.broken("board.json", data, err)
	}
	b.store = s
	if b.Agents == nil {
		b.Agents = map[string]*Agent{}
	}
	return b, data, nil
}

// broken logs a state file that does not parse and keeps a copy beside it
// as <name>.broken (rewritten only when its content changed), so a hand
// edit or a bad write can be recovered. The error it returns names both.
func (s *Store) broken(name string, data []byte, err error) error {
	path := filepath.Join(s.Dir, name)
	if old, rerr := os.ReadFile(path + ".broken"); rerr != nil || !bytes.Equal(old, data) {
		logx.For("board").Error("state file does not parse; fleet will not write over it until it is fixed or moved aside", "file", path, "err", err)
		_ = os.WriteFile(path+".broken", data, 0o644)
	}
	return fmt.Errorf("%s does not parse (%w); copy kept at %s.broken: fix the file or move it aside", path, err, path)
}

// Update runs fn on the board under an exclusive lock and saves the result.
// A result identical to the file on disk is not written: the watcher
// refreshes every second, and an idle fleet would otherwise rewrite the
// board each time (ADR-62). A board.json or closed.json that cannot be read
// is an error, never an empty board written over the user's state (ADR-113).
func (s *Store) Update(fn func(*Board) error) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(s.Dir, "board.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return err
	}
	defer sysx.Unlock(lf)
	b, old, err := s.load()
	if err != nil {
		return err
	}
	if len(b.LegacyClosed) > 0 {
		b.closedSet()
	}
	before := structure(b)
	if err := fn(b); err != nil {
		return err
	}
	if b.closedErr != nil {
		return b.closedErr
	}
	wroteClosed, err := s.saveClosed(b)
	if err != nil {
		return err
	}
	b.Schema = Schema
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if old != nil && bytes.Equal(data, old) {
		return nil
	}
	// Only a structural change is synced: an agent added or removed, a
	// close that moved one into closed.json, or a new boot stamp, which a
	// power cut must not lose (ADR-297). The watcher's scrape-only writes
	// (hash, last line, status) are redone within a second, so they get the
	// atomic rename without the fsync (ADR-113).
	return writeAtomic(s.path(), data, wroteClosed || structure(b) != before)
}

// structure is the board's agent set and their boot stamps as one
// comparable string.
func structure(b *Board) string {
	names := make([]string, 0, len(b.Agents))
	for n, a := range b.Agents {
		names = append(names, n+"\x01"+a.Boot)
	}
	sort.Strings(names)
	return strings.Join(names, "\x00")
}

// writeSync is fsx.WriteFileSync; tests count the calls.
var writeSync = fsx.WriteFileSync

// writeAtomic replaces path with data. With sync, the file and its directory
// are fsynced, so the new file also survives a power loss.
func writeAtomic(path string, data []byte, sync bool) error {
	if sync {
		return writeSync(path, data, 0o644)
	}
	return fsx.WriteFile(path, data, 0o644)
}

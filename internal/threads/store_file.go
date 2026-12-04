package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// fileStore is <home>/threads/state.json, written atomically.
type fileStore struct{ home string }

func (f *fileStore) kind() string { return "file" }

func (f *fileStore) path() string { return filepath.Join(f.home, "threads", "state.json") }

func (f *fileStore) load(context.Context) (*stored, error) {
	st := &stored{Threads: map[string]*record{}}
	b, err := os.ReadFile(f.path())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return &stored{Threads: map[string]*record{}}, fmt.Errorf("%s does not parse: %w", f.path(), err)
	}
	if st.Threads == nil {
		st.Threads = map[string]*record{}
	}
	return st, nil
}

// update reads, changes and writes the file. A file that does not parse
// is never written over.
func (f *fileStore) update(ctx context.Context, fn func(*stored)) error {
	st, err := f.load(ctx)
	if err != nil {
		return err
	}
	fn(st)
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path()), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path()), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.path())
}

func (f *fileStore) putThread(ctx context.Context, r record) error {
	// A reopen stays as a record too: its At keeps the tidy from pausing
	// the thread again at once, as a task CLI task's modified time does.
	return f.update(ctx, func(st *stored) { st.Threads[r.ID] = &r })
}

func (f *fileStore) putIdea(ctx context.Context, i Idea, again bool, _ Config) error {
	return f.update(ctx, func(st *stored) {
		for j := range st.Ideas {
			if st.Ideas[j].ID == i.ID {
				if again {
					st.Ideas[j].Seen++
					st.Ideas[j].Last = i.Last
					st.Ideas[j].Archived = false
				}
				return
			}
		}
		st.Ideas = append(st.Ideas, i)
	})
}

func (f *fileStore) focus(ctx context.Context, r record, start, _ bool) error {
	return f.update(ctx, func(st *stored) {
		switch {
		case start:
			st.Focus = r.ID
		case st.Focus == r.ID || r.ID == "":
			st.Focus = ""
		}
	})
}

func (f *fileStore) scanned(ctx context.Context, at time.Time) error {
	return f.update(ctx, func(st *stored) { st.ScanAt = at })
}

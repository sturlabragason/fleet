package feed

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Keep is how many cards the store keeps that the user has not swiped.
const Keep = 60

// DismissedFor is how long a swiped card stays for undo.
const DismissedFor = 7 * 24 * time.Hour

// Path is the store: one JSON file beside the panels.
func Path(home string) string { return filepath.Join(home, "sidepanes", "feed.json") }

// mu serialises this process's read-modify-writes; lock serialises them
// with other processes: the panels pane ingests the admiral's turns and the
// overview adds agent cards.
var mu sync.Mutex

// lock takes the store's file lock; the returned func releases it.
func lock(home string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(Path(home)), 0o700); err != nil {
		return nil, fmt.Errorf("feed dir: %w", err)
	}
	lf, err := os.OpenFile(Path(home)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("feed lock: %w", err)
	}
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		lf.Close()
		return nil, fmt.Errorf("feed lock: %w", err)
	}
	return func() {
		_ = sysx.Flock(lf, sysx.LockUn)
		lf.Close()
	}, nil
}

func load(home string) ([]Card, error) {
	b, err := os.ReadFile(Path(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read feed: %w", err)
	}
	var cs []Card
	if err := json.Unmarshal(b, &cs); err != nil {
		return nil, fmt.Errorf("parse feed: %w", err)
	}
	return cs, nil
}

func save(home string, cs []Card) error {
	b, err := json.Marshal(cs)
	if err != nil {
		return fmt.Errorf("encode feed: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(Path(home)), 0o700); err != nil {
		return fmt.Errorf("feed dir: %w", err)
	}
	return fsx.WriteFile(Path(home), b, 0o600)
}

func update(home string, fn func([]Card) ([]Card, bool)) error {
	mu.Lock()
	defer mu.Unlock()
	unlock, err := lock(home)
	if err != nil {
		return err
	}
	defer unlock()
	cs, err := load(home)
	if err != nil {
		return err
	}
	cs, changed := fn(cs)
	if !changed {
		return nil
	}
	return save(home, cs)
}

// List is the cards the user has not swiped, newest first, and how many
// swiped ones an undo can bring back.
func List(home string) (open []Card, dismissed int, err error) {
	mu.Lock()
	cs, err := load(home)
	mu.Unlock()
	for _, c := range cs {
		if c.Dismissed.IsZero() {
			open = append(open, c)
		} else {
			dismissed++
		}
	}
	return open, dismissed, err
}

// Ingest adds new cards and refreshes the text of known ones (a turn still
// running grows), keeping their seen and swiped marks; it drops swiped
// cards past DismissedFor and the oldest open ones past Keep.
func Ingest(home string, in []Card, now time.Time) error {
	return update(home, func(cs []Card) ([]Card, bool) {
		changed := false
		for _, n := range in {
			i := slices.IndexFunc(cs, func(c Card) bool { return c.ID == n.ID })
			if i < 0 {
				cs, changed = append(cs, n), true
				continue
			}
			if !same(cs[i], n) {
				n.Seen, n.Dismissed, n.Answered, n.Answer = cs[i].Seen, cs[i].Dismissed, cs[i].Answered, cs[i].Answer
				cs[i], changed = n, true
			}
		}
		slices.SortStableFunc(cs, func(a, b Card) int { return b.T.Compare(a.T) })
		kept, open := cs[:0], 0
		for _, c := range cs {
			switch {
			case !c.Dismissed.IsZero() && now.Sub(c.Dismissed) > DismissedFor:
				changed = true
			case c.Dismissed.IsZero() && open >= Keep:
				changed = true
			default:
				if c.Dismissed.IsZero() {
					open++
				}
				kept = append(kept, c)
			}
		}
		return kept, changed
	})
}

// same reports whether a fresh read of a card changes nothing the store
// keeps; the user's marks are not part of it.
func same(a, b Card) bool {
	return a.Body == b.Body && a.T.Equal(b.T) && a.Session == b.Session &&
		slices.Equal(a.Agents, b.Agents) && slices.Equal(a.Files, b.Files) && slices.Equal(a.Links, b.Links) &&
		slices.Equal(a.Mentions, b.Mentions)
}

// ErrGone is a card id the store no longer has.
var ErrGone = errors.New("that card is gone")

// mark sets one card's field through set; false from set means no change.
func mark(home, id string, set func(*Card) bool) (Card, error) {
	var out Card
	found := false
	err := update(home, func(cs []Card) ([]Card, bool) {
		i := slices.IndexFunc(cs, func(c Card) bool { return c.ID == id })
		if i < 0 {
			return cs, false
		}
		found = true
		changed := set(&cs[i])
		out = cs[i]
		return cs, changed
	})
	if err == nil && !found {
		err = ErrGone
	}
	return out, err
}

// Seen marks the card read; it stays until swiped.
func Seen(home, id string, now time.Time) error {
	_, err := mark(home, id, func(c *Card) bool {
		if !c.Seen.IsZero() {
			return false
		}
		c.Seen = now
		return true
	})
	return err
}

// Answer marks the card answered with the user's answer, and read
// (ADR-345); it stays until swiped.
func Answer(home, id, answer string, now time.Time) (Card, error) {
	return mark(home, id, func(c *Card) bool {
		if c.Seen.IsZero() {
			c.Seen = now
		}
		c.Answered, c.Answer = now, answer
		return true
	})
}

// Dismiss swipes the card away: it leaves the pane and stays for Undo. It
// does not touch any open item the card's text names.
func Dismiss(home, id string, now time.Time) (Card, error) {
	return mark(home, id, func(c *Card) bool {
		if c.Seen.IsZero() {
			c.Seen = now
		}
		c.Dismissed = now
		return true
	})
}

// Undo brings back the card swiped last; ErrGone when there is none.
func Undo(home string) (Card, error) {
	var out Card
	err := update(home, func(cs []Card) ([]Card, bool) {
		last := -1
		for i, c := range cs {
			if !c.Dismissed.IsZero() && (last < 0 || c.Dismissed.After(cs[last].Dismissed)) {
				last = i
			}
		}
		if last < 0 {
			return cs, false
		}
		cs[last].Dismissed = time.Time{}
		out = cs[last]
		return cs, true
	})
	if err == nil && out.ID == "" {
		err = ErrGone
	}
	return out, err
}

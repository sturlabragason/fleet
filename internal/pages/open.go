package pages

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Open is a page answer fleet keeps until the work it asks for is done
// (ADR-268): who it went to, how, and when fleet last told the admiral.
type Open struct {
	Answer
	// To is the agent the answer went to; "" is the admiral.
	To string `json:"to,omitempty"`
	// How is "author", "resumed", "spawned" or "admiral".
	How      string    `json:"how"`
	RoutedAt time.Time `json:"routed_at"`
	// Told is when the admiral was last told; Tells counts the times.
	Told  time.Time `json:"told"`
	Tells int       `json:"tells,omitempty"`
	// Routes counts the agents it went to, so a closed one is replaced a
	// bounded number of times.
	Routes int `json:"routes,omitempty"`
}

// Key is how fleet_note done= names it: "page:<page>".
func (o Open) Key() string { return KeyPrefix + o.Page }

// KeyPrefix starts an open answer's key.
const KeyPrefix = "page:"

// Brief is the one-line view for the brief and handoffs.
func (o Open) Brief(now time.Time) string {
	who := "the admiral"
	if o.To != "" {
		who = o.To + " (" + o.How + ")"
	}
	return fmt.Sprintf("[%s] sent %s, with %s for %s: %q", o.Key(), o.Sent().Format("Jan 2 15:04"),
		who, now.Sub(o.RoutedAt).Round(time.Minute), o.Short())
}

// Short is the answer line, cut to fit one brief line.
func (o Open) Short() string {
	r := []rune(o.Line)
	if len(r) > 160 {
		return string(r[:159]) + "…"
	}
	return o.Line
}

func openPath(home string) string { return filepath.Join(home, "answers.json") }

// OpenAnswers is every open answer, oldest first.
func OpenAnswers(home string) ([]Open, error) {
	m, err := readOpen(home)
	if err != nil {
		return nil, err
	}
	out := make([]Open, 0, len(m))
	for _, o := range m {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Open) int { return int(a.T - b.T) })
	return out, nil
}

// UpdateOpen runs fn on the open answers by page under a lock, and saves
// what fn leaves; the resident poll and fleet_note done= both write it.
func UpdateOpen(home string, fn func(m map[string]Open) error) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("fleet home: %w", err)
	}
	lf, err := os.OpenFile(openPath(home)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open answers lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("lock open answers: %w", err)
	}
	defer sysx.Unlock(lf)
	m, err := readOpen(home)
	if err != nil {
		return err
	}
	if err := fn(m); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode open answers: %w", err)
	}
	if err := fsx.WriteFileSync(openPath(home), data, 0o600); err != nil {
		return fmt.Errorf("write open answers: %w", err)
	}
	return nil
}

// CloseOpen drops the open answer key ("page:<page>" or the page name)
// and returns it; ok is false when none was open.
func CloseOpen(home, key string) (o Open, ok bool, err error) {
	page := strings.TrimPrefix(key, KeyPrefix)
	err = UpdateOpen(home, func(m map[string]Open) error {
		o, ok = m[page]
		delete(m, page)
		return nil
	})
	return o, ok, err
}

func readOpen(home string) (map[string]Open, error) {
	m := map[string]Open{}
	data, err := os.ReadFile(openPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read open answers: %w", err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse open answers: %w", err)
	}
	return m, nil
}

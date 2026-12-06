package deck

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// State is home/deck.json: what the user skipped and answered from the
// deck, and which card each key of the published deck page stands for.
type State struct {
	Skipped  map[string]time.Time `json:"skipped,omitempty"`
	Answered map[string]time.Time `json:"answered,omitempty"`
	Keys     map[string]string    `json:"keys,omitempty"`  // decide-deck key -> card id
	Round    int                  `json:"round,omitempty"` // of the last deck page published
}

const stateFile = "deck.json"

// Load reads the state; none yet is an empty state.
func Load(home string) (State, error) {
	var st State
	data, err := os.ReadFile(filepath.Join(home, stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("read deck state: %w", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("parse deck state: %w", err)
	}
	return st, nil
}

// Update changes the state under a lock, so the deck and the resident poll
// never drop each other's writes.
func Update(home string, fn func(*State)) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("deck home: %w", err)
	}
	lf, err := os.OpenFile(filepath.Join(home, stateFile+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("deck lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("deck lock: %w", err)
	}
	defer sysx.Unlock(lf)
	st, err := Load(home)
	if err != nil {
		return err
	}
	fn(&st)
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encode deck state: %w", err)
	}
	if err := fsx.WriteFile(filepath.Join(home, stateFile), data, 0o600); err != nil {
		return fmt.Errorf("write deck state: %w", err)
	}
	return nil
}

// Skip sends the card to the back of the deck.
func Skip(home, id string, now time.Time) error {
	return Update(home, func(st *State) { st.Skipped = set(st.Skipped, id, now) })
}

// Answered marks the card done, so the deck drops it before the board or
// the page shows the answer.
func Answered(home, id string, now time.Time) error {
	return Update(home, func(st *State) {
		st.Answered = set(st.Answered, id, now)
		delete(st.Skipped, id)
	})
}

// Prune forgets skips and answers of cards no longer open anywhere.
func (st *State) Prune(open map[string]bool) {
	for _, m := range []map[string]time.Time{st.Skipped, st.Answered} {
		for id := range m {
			if !open[id] {
				delete(m, id)
			}
		}
	}
}

func set(m map[string]time.Time, id string, t time.Time) map[string]time.Time {
	if m == nil {
		m = map[string]time.Time{}
	}
	m[id] = t
	return m
}

// Saved is a decision page an agent published, kept so its cards join the
// deck: the brief, who published it and when, and where and how that agent
// ran, so an answer can start a fresh agent in its place once its closed
// record is gone (ADR-268).
type Saved struct {
	Brief     page.Brief  `json:"brief"`
	Author    string      `json:"author,omitempty"`
	Published time.Time   `json:"published"`
	Dir       string      `json:"dir,omitempty"`
	Profile   string      `json:"profile,omitempty"`
	Card      *board.Card `json:"card,omitempty"`
	// Source is the decision-brief/1 file a registered page was built from
	// (`fleet page register`), whole, for a fresh agent acting on its answer.
	Source json.RawMessage `json:"source,omitempty"`
	// Expired is when fleet deleted the page unanswered (ADR-291); its
	// cards stay on the deck until answered there.
	Expired time.Time `json:"expired,omitzero"`
}

func pagesDir(home string) string    { return filepath.Join(home, "deck", "pages") }
func answeredDir(home string) string { return filepath.Join(home, "deck", "answered") }

// AnsweredKeep is how long a dropped page stays in deck/answered for the
// agent that acts on its answer.
const AnsweredKeep = 30 * 24 * time.Hour

func pagePath(dir, page string) string { return filepath.Join(dir, page+".json") }

// SavePage keeps s's cards for the deck. The deck's own page is not kept.
func SavePage(home string, s Saved) error {
	if len(s.Brief.Decisions) == 0 || s.Brief.Page == PageName {
		return nil
	}
	if err := os.MkdirAll(pagesDir(home), 0o700); err != nil {
		return fmt.Errorf("deck pages dir: %w", err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode saved page: %w", err)
	}
	if err := fsx.WriteFile(pagePath(pagesDir(home), s.Brief.Page), data, 0o600); err != nil {
		return fmt.Errorf("save page %s: %w", s.Brief.Page, err)
	}
	return nil
}

// FindPage is the saved page name, in the deck or dropped from it, and the
// file it is in.
func FindPage(home, name string) (Saved, string, bool) {
	for _, dir := range []string{pagesDir(home), answeredDir(home)} {
		p := pagePath(dir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s Saved
		if json.Unmarshal(data, &s) == nil {
			return s, p, true
		}
	}
	return Saved{}, "", false
}

// OnDeck reports whether path, from FindPage, is a page still on the deck
// rather than one dropped from it.
func OnDeck(home, path string) bool { return filepath.Dir(path) == pagesDir(home) }

// Pages is every saved page. One that can't be read is named in the error;
// the others still count.
func Pages(home string) ([]Saved, error) {
	ents, err := os.ReadDir(pagesDir(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read deck pages: %w", err)
	}
	var out []Saved
	var errs []error
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(pagesDir(home), e.Name()))
		var s Saved
		if err == nil {
			err = json.Unmarshal(data, &s)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("saved page %s: %w", e.Name(), err))
			continue
		}
		out = append(out, s)
	}
	return out, errors.Join(errs...)
}

// DropPage takes a saved page off the deck: it was answered or deleted. It
// moves to deck/answered, so the agent that acts on its answer still finds
// its author and brief (FindPage), and answered pages older than
// AnsweredKeep are deleted. It returns the page's new file, "" when there
// was none.
func DropPage(home, name string, now time.Time) (string, error) {
	if err := os.MkdirAll(answeredDir(home), 0o700); err != nil {
		return "", fmt.Errorf("deck answered dir: %w", err)
	}
	pruneAnswered(home, now)
	to := pagePath(answeredDir(home), name)
	err := os.Rename(pagePath(pagesDir(home), name), to)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("drop saved page %s: %w", name, err)
	}
	// The age that pruneAnswered goes by starts at the drop, not the publish.
	if err := os.Chtimes(to, now, now); err != nil {
		return to, fmt.Errorf("date dropped page %s: %w", name, err)
	}
	return to, nil
}

func pruneAnswered(home string, now time.Time) {
	ents, _ := os.ReadDir(answeredDir(home)) // a dir that can't be read has nothing to prune
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > AnsweredKeep {
			_ = os.Remove(filepath.Join(answeredDir(home), e.Name())) // best effort; the next drop tries again
		}
	}
}

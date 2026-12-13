package tips

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/runs"
)

// FileName is the tip state in the fleet home.
const FileName = "tips.json"

// State is what fleet remembers about tips. Several processes write it (the
// resident poll, the CLI, the MCP server); a lost update costs at most one
// repeated or skipped tip, so there is no lock.
type State struct {
	Current *Current             `json:"current,omitempty"`
	Last    time.Time            `json:"last,omitzero"` // when the newest tip went up
	Shown   map[string]time.Time `json:"shown,omitempty"`
	Hidden  map[string]bool      `json:"hidden,omitempty"`
	Used    map[string]time.Time `json:"used,omitempty"` // feature -> last use seen
	// Surfaced is when a registry feature was last listed in the admiral's
	// brief (ADR-335).
	Surfaced map[string]time.Time `json:"surfaced,omitempty"`
}

// Current is the tip on show.
type Current struct {
	ID    string    `json:"id"`
	Agent string    `json:"agent,omitempty"` // fills {agent}
	At    time.Time `json:"at"`
	Told  bool      `json:"told,omitempty"` // passed to the admiral already
}

// Tip is the current tip filled in; false when its id is unknown.
func (c *Current) Tip() (Tip, bool) {
	t, ok := ByID(c.ID)
	return t.Fill(c.Agent), ok
}

func path(home string) string { return filepath.Join(home, FileName) }

// Load reads the state; a missing or unreadable file is an empty state.
func Load(home string) *State {
	st := &State{}
	b, err := os.ReadFile(path(home))
	if err == nil {
		_ = json.Unmarshal(b, st) // a torn file starts over: tips are advisory
	}
	if st.Shown == nil {
		st.Shown = map[string]time.Time{}
	}
	if st.Hidden == nil {
		st.Hidden = map[string]bool{}
	}
	if st.Used == nil {
		st.Used = map[string]time.Time{}
	}
	if st.Surfaced == nil {
		st.Surfaced = map[string]time.Time{}
	}
	return st
}

// Save writes the state atomically.
func (st *State) Save(home string) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("encode tips: %w", err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return fmt.Errorf("tips dir: %w", err)
	}
	f, err := os.CreateTemp(home, ".tips-*")
	if err != nil {
		return fmt.Errorf("tips temp: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return fmt.Errorf("write tips: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close tips: %w", err)
	}
	if err := os.Rename(f.Name(), path(home)); err != nil {
		return fmt.Errorf("save tips: %w", err)
	}
	return nil
}

// update loads, applies fn and saves.
func update(home string, fn func(st *State)) error {
	st := Load(home)
	fn(st)
	return st.Save(home)
}

// MarkUsed records that the user used a feature, so its tip is skipped.
// Names that are no tip's feature are ignored without touching the file.
func MarkUsed(home, feature string, now time.Time) error {
	if !IsFeature(feature) {
		return nil
	}
	return update(home, func(st *State) { st.Used[feature] = now })
}

// known is a tip or registry feature id, which Hide and Unhide take.
func known(id string) bool {
	_, tip := ByID(id)
	_, feat := FeatureByID(id)
	return tip || feat
}

// Hide is "don't show again" for one tip or feature (declined, ADR-335);
// "current" hides the tip on show.
func Hide(home, id string) (string, error) {
	st := Load(home)
	if id == "current" {
		if st.Current == nil {
			return "", errors.New("no tip on show")
		}
		id = st.Current.ID
	}
	if !known(id) {
		return "", fmt.Errorf("no tip or feature %q: fleet tips and fleet tips features list them", id)
	}
	st.Hidden[id] = true
	if st.Current != nil && st.Current.ID == id {
		st.Current = nil
	}
	return id, st.Save(home)
}

// Unhide shows a hidden tip again.
func Unhide(home, id string) error {
	if !known(id) {
		return fmt.Errorf("no tip or feature %q: fleet tips and fleet tips features list them", id)
	}
	return update(home, func(st *State) { delete(st.Hidden, id) })
}

// LedgerUsed is the features the run ledger (ADR-170) shows the user has
// used: a squad lead ran, or the user took over an agent's session.
func LedgerUsed(home string) map[string]bool {
	used := map[string]bool{}
	f, err := os.Open(runs.Path(home))
	if err != nil {
		return used // no ledger yet: nothing used
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var r struct {
			Leader bool           `json:"leader"`
			Sends  map[string]int `json:"sends"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.Leader {
			used["squad"] = true
		}
		if r.Sends["takeover"] > 0 {
			used["takeover"] = true
		}
	}
	return used
}

// AllUsed is every feature the user has used: the run ledger's and the ones
// recorded in st.
func (st *State) AllUsed(home string) map[string]bool {
	used := LedgerUsed(home)
	for f := range st.Used {
		used[f] = true
	}
	return used
}

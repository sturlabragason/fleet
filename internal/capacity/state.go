package capacity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/sysx"
)

// FileName is the state file in the fleet home: what every fleet process
// must agree on about the accounts, kept after the agents that showed it
// close.
const FileName = "capacity.json"

// State is the shared account state.
type State struct {
	Limited map[string]Episode `json:"limited,omitempty"`
	Usage   map[string]Reading `json:"usage,omitempty"`
	// Meters is every limit window each account or tool reported, by
	// account or profile name, for the usage side pane.
	Meters map[string]Meter `json:"meters,omitempty"`
}

// Meter is one account's or tool's limit windows as last read.
type Meter struct {
	Windows []Window  `json:"windows"`
	At      time.Time `json:"at"`
}

// Window is one limit window in percent used: Kind "5h", "weekly" or
// "month"; Group names a tool's model group (agy has two).
type Window struct {
	Group string    `json:"group,omitempty"`
	Kind  string    `json:"kind"`
	Used  float64   `json:"used_pct"`
	Reset time.Time `json:"reset,omitzero"`
}

// Episode is one hit usage limit: the account takes nothing until Until.
// Told is the Until the admiral was told about, so it hears of an episode
// once across processes.
type Episode struct {
	Until time.Time `json:"until"`
	Told  time.Time `json:"told,omitzero"`
}

// Reading is a measured use of the account's 5-hour window, in percent.
type Reading struct {
	Used  float64   `json:"used_pct"`
	Reset time.Time `json:"reset,omitzero"`
	At    time.Time `json:"at"`
}

// Load reads the state; a missing or unreadable file is the empty state.
func Load(home string) State {
	var st State
	if b, err := os.ReadFile(filepath.Join(home, FileName)); err == nil {
		_ = json.Unmarshal(b, &st) // a torn or old file is the empty state
	}
	return st
}

// Update changes the state under a lock, so two processes can't both see
// an episode untold and both tell it. fn returns whether it changed
// anything; only then is the file written, atomically.
func Update(home string, fn func(*State) bool) error {
	lf, err := os.OpenFile(filepath.Join(home, FileName+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("capacity lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("capacity lock: %w", err)
	}
	defer sysx.Unlock(lf)
	st := Load(home)
	if !fn(&st) {
		return nil
	}
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("capacity state: %w", err)
	}
	p := filepath.Join(home, FileName)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("capacity state: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("capacity state: %w", err)
	}
	return nil
}

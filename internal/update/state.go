package update

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
)

// State is what the updater remembers between passes and re-execs, in
// <home>/update/state.json.
type State struct {
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Latest    string    `json:"latest,omitempty"`
	// Staged is a verified download of a newer release, waiting for a quiet
	// moment, at <home>/update/fleet-<Staged>.
	Staged    string `json:"staged,omitempty"`
	StagedSum string `json:"staged_sha256,omitempty"`
	// Failed is the last release that could not be installed, and why.
	Failed   string    `json:"failed,omitempty"`
	FailedAt time.Time `json:"failed_at,omitzero"`
	Err      string    `json:"error,omitempty"`
	Applied  *Applied  `json:"applied,omitempty"`
}

// Applied records the last upgrade.
type Applied struct {
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
	Exe  string    `json:"exe"`
}

// Dir is where the updater keeps its state and downloads.
func Dir(home string) string { return filepath.Join(home, "update") }

func statePath(home string) string { return filepath.Join(Dir(home), "state.json") }

// Load reads the state; a missing or broken file is an empty state.
func Load(home string) State {
	var s State
	if data, err := os.ReadFile(statePath(home)); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = State{}
		}
	}
	return s
}

func save(home string, s State) error {
	if err := os.MkdirAll(Dir(home), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsx.WriteFile(statePath(home), data, 0o600)
}

// saveLogged is save where the caller goes on either way: a state file that
// cannot be written only means the next check comes sooner.
func saveLogged(home string, s State) {
	if err := save(home, s); err != nil {
		logx.For("update").Warn("state not saved", "err", err)
	}
}

// Announce returns the note an admiral sees once per upgrade on its next
// tool result, "" when there is nothing new for who. running is the build
// this process runs: the note waits until the admiral's server is on it.
func Announce(home, running, who string, now time.Time) string {
	s := Load(home)
	a := s.Applied
	if a == nil || !sameRelease(a.To, running) || now.Sub(a.At) > AnnounceFor {
		return ""
	}
	if who == "" {
		who = "main"
	}
	mark := filepath.Join(Dir(home), "announced-"+a.To+"-"+strings.ReplaceAll(who, "/", "_"))
	f, err := os.OpenFile(mark, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ""
	}
	f.Close()
	return fmt.Sprintf("\n[fleet upgraded itself: %s → %s. fleet_changes shows what's new; [update] auto = false in config.toml turns this off.]", a.From, a.To)
}

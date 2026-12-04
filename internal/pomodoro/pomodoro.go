// Package pomodoro is the user's fixed-length focus timer (ADR-286): focus,
// a short break, again for a set of rounds, then a long break. The state is
// one small file with the phase's start time, so a redraw or a restart of
// fleet picks it up where it was; the watcher moves it on and announces
// each phase change, the panels side pane draws it.
package pomodoro

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Phase is what the timer is in; Off is stopped.
type Phase string

const (
	Off        Phase = ""
	Focus      Phase = "focus"
	ShortBreak Phase = "break"
	LongBreak  Phase = "long break"
)

// Config is [pomodoro] in config.toml.
type Config struct {
	Focus, ShortBreak, LongBreak time.Duration
	Rounds                       int
}

// Default is the timer with no [pomodoro] section.
var Default = Config{Focus: 20 * time.Minute, ShortBreak: 5 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 4}

// LoadConfig reads [pomodoro] focus, short_break, long_break and rounds
// over Default. It is read on each use, so an edit applies at once; a
// value that does not parse keeps its default.
func LoadConfig() (Config, error) {
	c := Default
	path := prefs.Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["pomodoro"]
	for key, p := range map[string]*time.Duration{"focus": &c.Focus, "short_break": &c.ShortBreak, "long_break": &c.LongBreak} {
		if v, ok := conf.Dur(sec, key); ok && v > 0 {
			*p = v
		}
	}
	if v, err := strconv.Atoi(strings.TrimSpace(conf.Str(sec, "rounds"))); err == nil && v > 0 {
		c.Rounds = v
	}
	return c, nil
}

// Len is how long phase p lasts.
func (c Config) Len(p Phase) time.Duration {
	switch p {
	case Focus:
		return c.Focus
	case ShortBreak:
		return c.ShortBreak
	case LongBreak:
		return c.LongBreak
	}
	return 0
}

// State is home/pomodoro.json. Start is when the running phase started,
// moved later by every pause, so the time left is always Len - (now-Start);
// Paused is when a pause began, zero while it runs.
type State struct {
	Phase  Phase     `json:"phase,omitempty"`
	Round  int       `json:"round,omitempty"`
	Start  time.Time `json:"start,omitzero"`
	Paused time.Time `json:"paused,omitzero"`
}

// Running is whether a set is under way, paused or not.
func (s State) Running() bool { return s.Phase != Off }

// Left is the time left in the phase at now.
func (s State) Left(c Config, now time.Time) time.Duration {
	if !s.Paused.IsZero() {
		now = s.Paused
	}
	return min(max(c.Len(s.Phase)-now.Sub(s.Start), 0), c.Len(s.Phase))
}

// next is the phase after s, starting at at: focus is followed by a short
// break, the last round's focus by the long break, a short break by the
// next round's focus, and the long break ends the set.
func next(c Config, s State, at time.Time) State {
	switch s.Phase {
	case Focus:
		if s.Round >= c.Rounds {
			return State{Phase: LongBreak, Round: s.Round, Start: at}
		}
		return State{Phase: ShortBreak, Round: s.Round, Start: at}
	case ShortBreak:
		return State{Phase: Focus, Round: s.Round + 1, Start: at}
	}
	return State{}
}

// Advance moves a running, unpaused s past every phase that ended by now,
// each starting when the one before it ran out. changed says whether the
// phase moved; a long gap (fleet was down) can pass several at once.
func Advance(c Config, s State, now time.Time) (State, bool) {
	changed := false
	for s.Running() && s.Paused.IsZero() {
		end := s.Start.Add(c.Len(s.Phase))
		if now.Before(end) {
			break
		}
		s, changed = next(c, s, end), true
	}
	return s, changed
}

// ErrOp is an op the timer does not know.
var ErrOp = errors.New("usage: fleet pomodoro [start|pause|resume|skip|stop|status]")

// Do applies op to s at now, after Advance. start begins a set at focus 1
// (or resumes a pause), skip ends the phase now, stop ends the set, status
// changes nothing. msg says where the timer is after it.
func Do(c Config, s State, op string, now time.Time) (State, string, error) {
	s, _ = Advance(c, s, now)
	switch op {
	case "start":
		switch {
		case s.Running() && s.Paused.IsZero():
			return s, "already running: " + Describe(c, s, now), nil
		case s.Running():
			return Do(c, s, "resume", now)
		}
		s = State{Phase: Focus, Round: 1, Start: now}
	case "pause":
		if !s.Running() || !s.Paused.IsZero() {
			return s, "", errors.New("no running pomodoro to pause")
		}
		s.Paused = now
	case "resume":
		if s.Paused.IsZero() {
			return s, "", errors.New("no paused pomodoro to resume")
		}
		s.Start, s.Paused = s.Start.Add(now.Sub(s.Paused)), time.Time{}
	case "skip":
		if !s.Running() {
			return s, "", errors.New("no pomodoro running · fleet pomodoro start begins one")
		}
		s = next(c, s, now)
	case "stop":
		s = State{}
	case "status":
	default:
		return s, "", ErrOp
	}
	return s, Describe(c, s, now), nil
}

// Describe is s in one plain line: "focus 12:34 left · round 2/4".
func Describe(c Config, s State, now time.Time) string {
	if !s.Running() {
		return "pomodoro stopped"
	}
	d := fmt.Sprintf("%s %s left · round %d/%d", s.Phase, Clock(s.Left(c, now)), s.Round, c.Rounds)
	if !s.Paused.IsZero() {
		d += " · paused"
	}
	return d
}

// Clock is d as mm:ss, rounded up so a running phase never shows 00:00.
func Clock(d time.Duration) string {
	sec := int((d + time.Second - 1) / time.Second)
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

// Announce is the line a phase change says, on the desktop and to the admiral.
func Announce(c Config, s State) string {
	switch s.Phase {
	case Focus:
		return fmt.Sprintf("pomodoro: focus, round %d/%d, %s", s.Round, c.Rounds, Clock(c.Focus))
	case ShortBreak:
		return "pomodoro: short break, " + Clock(c.ShortBreak)
	case LongBreak:
		return "pomodoro: long break, " + Clock(c.LongBreak) + "; the set ends after it"
	}
	return "pomodoro: set done; fleet pomodoro start begins another"
}

// Path is the state file in the fleet home.
func Path(home string) string { return filepath.Join(home, "pomodoro.json") }

// Load reads the state; a missing or broken file is a stopped timer.
func Load(home string) State {
	var s State
	if b, err := os.ReadFile(Path(home)); err == nil {
		_ = json.Unmarshal(b, &s) // a broken file is a stopped timer
	}
	return s
}

// Update runs fn on the state under a lock on its file and saves what fn
// returns when it differs, so the watcher and the CLI never act on each
// other's stale read.
func Update(home string, fn func(State) (State, error)) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("pomodoro home: %w", err)
	}
	lf, err := os.OpenFile(Path(home)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("pomodoro lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("pomodoro lock: %w", err)
	}
	defer sysx.Unlock(lf)
	old := Load(home)
	s, err := fn(old)
	if err != nil || s.same(old) {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode pomodoro: %w", err)
	}
	if err := fsx.WriteFile(Path(home), b, 0o600); err != nil {
		return fmt.Errorf("write pomodoro: %w", err)
	}
	return nil
}

func (s State) same(o State) bool {
	return s.Phase == o.Phase && s.Round == o.Round && s.Start.Equal(o.Start) && s.Paused.Equal(o.Paused)
}

package rounds

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Jobs, in the order a tick runs them: the trial's baseline before
// anything changes, expired pages swept before a round so their cards are
// in it, the trial's result before the round that carries it.
const (
	JobTrialStart = "trial-start"
	JobSweep      = "sweep"
	JobTrial      = "trial"
	JobRound      = "round"
	JobWeekly     = "weekly"
)

// Grace is how late a slot may still run: a laptop that slept through
// 09:00 and wakes at 10:30 gets its round; one that wakes after the
// afternoon round would have run gets that one instead. PROPOSED by us.
var Grace = map[string]time.Duration{JobRound: 5 * time.Hour, JobWeekly: 48 * time.Hour}

// sweepEvery is how often expired pages are looked for.
const sweepEvery = 12 * time.Hour

// State is home/rounds.json: the slot each job last ran for, and the trial.
type State struct {
	Last  map[string]time.Time `json:"last,omitempty"`
	Trial *Trial               `json:"trial,omitempty"`
}

// Trial is the one-week trial: the baseline taken at its start and, once
// compared, the result page.
type Trial struct {
	Start    time.Time `json:"start"`
	Until    time.Time `json:"until"`
	Baseline Metrics   `json:"baseline"`
	Result   *Metrics  `json:"result,omitempty"`
	Page     string    `json:"page,omitempty"`
}

// Job is one due job: its slot (the calendar time it runs for) and, when
// the slot is past its grace, Stale: it is recorded, not run.
type Job struct {
	Name  string
	Slot  time.Time
	Stale bool
}

// Due is what a tick at now runs, in tick order.
func Due(c Config, st State, now time.Time) []Job {
	var out []Job
	if !c.TrialUntil.IsZero() && st.Trial == nil && now.Before(TrialAt(c)) {
		out = append(out, Job{Name: JobTrialStart, Slot: now})
	}
	if c.PageDays > 0 && now.Sub(st.Last[JobSweep]) >= sweepEvery {
		out = append(out, Job{Name: JobSweep, Slot: now})
	}
	if t := st.Trial; t != nil && t.Result == nil && !c.TrialUntil.IsZero() {
		if at := TrialAt(c); !now.Before(at) {
			out = append(out, Job{Name: JobTrial, Slot: at})
		}
	}
	slot := func(name string, s time.Time) {
		if !s.IsZero() && s.After(st.Last[name]) {
			// The first slot after switching a part on is recorded, not
			// run: turning rounds on at 11:00 does not hold a 09:00 round.
			first := st.Last[name].IsZero()
			out = append(out, Job{Name: name, Slot: s, Stale: first || now.Sub(s) > Grace[name]})
		}
	}
	slot(JobRound, LastDaily(c.Times, now))
	if c.Weekly.On {
		slot(JobWeekly, LastWeekly(c.Weekly, now))
	}
	return out
}

// TrialAt is when the trial's result is due: its day, at the first round
// time (09:00 without rounds).
func TrialAt(c Config) time.Time {
	k := Clock{9, 0}
	if len(c.Times) > 0 {
		k = c.Times[0]
		for _, t := range c.Times {
			if t.H*60+t.M < k.H*60+k.M {
				k = t
			}
		}
	}
	return at(c.TrialUntil, k)
}

func at(day time.Time, k Clock) time.Time {
	y, m, d := day.Date()
	return time.Date(y, m, d, k.H, k.M, 0, 0, day.Location())
}

// LastDaily is the latest of times, today or yesterday, at or before now;
// zero with no times.
func LastDaily(times []Clock, now time.Time) time.Time {
	var best time.Time
	for _, day := range []time.Time{now, now.AddDate(0, 0, -1)} {
		for _, k := range times {
			if t := at(day, k); !t.After(now) && t.After(best) {
				best = t
			}
		}
	}
	return best
}

// NextDaily is the first of times after now.
func NextDaily(times []Clock, now time.Time) time.Time {
	var best time.Time
	for _, day := range []time.Time{now, now.AddDate(0, 0, 1)} {
		for _, k := range times {
			if t := at(day, k); t.After(now) && (best.IsZero() || t.Before(best)) {
				best = t
			}
		}
	}
	return best
}

// LastWeekly is w's latest time at or before now.
func LastWeekly(w Weekly, now time.Time) time.Time {
	for i := range 8 {
		day := now.AddDate(0, 0, -i)
		if t := at(day, w.At); day.Weekday() == w.Day && !t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// NextWeekly is w's first time after now.
func NextWeekly(w Weekly, now time.Time) time.Time {
	for i := range 8 {
		day := now.AddDate(0, 0, i)
		if t := at(day, w.At); day.Weekday() == w.Day && t.After(now) {
			return t
		}
	}
	return time.Time{}
}

func statePath(home string) string { return filepath.Join(home, "rounds.json") }

// LoadState reads the state; none yet is empty.
func LoadState(home string) (State, error) {
	var st State
	data, err := os.ReadFile(statePath(home))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("read rounds state: %w", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("parse rounds state: %w", err)
	}
	return st, nil
}

// SaveState writes it.
func SaveState(home string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode rounds state: %w", err)
	}
	if err := fsx.WriteFileSync(statePath(home), data, 0o600); err != nil {
		return fmt.Errorf("write rounds state: %w", err)
	}
	return nil
}

// Lock holds home/rounds.lock until unlock is called, so a timer tick and a
// manual run never run the same round twice. ok is false when another
// holds it.
func Lock(home string) (unlock func(), ok bool, err error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, false, fmt.Errorf("fleet home: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(home, "rounds.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("rounds lock: %w", err)
	}
	if err := sysx.Flock(f, sysx.LockEx|sysx.LockNB); err != nil {
		f.Close()
		return nil, false, nil //nolint:nilerr // held by another tick: not an error, nothing to do
	}
	return func() { sysx.Unlock(f); f.Close() }, true, nil
}

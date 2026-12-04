package threads

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Fleet keeps the threads tidy itself (ADR-272), so the user is never
// asked to pause or park one: an open thread nobody is on that has had no
// activity for Config.PauseAfter is paused with its next step, and after
// Config.ParkAfter parked; one that new activity lifted out of a pause or
// park is written back as open. Let go stays let go. Each change carries an
// "auto: …" reason that fleet_thread show prints; pause, reopen and let go
// undo it.

// TidyEvery is how often Tidy runs at most; TidyDue keeps the clock.
const TidyEvery = 10 * time.Minute

// TidyDue reports whether a tidy is due under home and, when it is, claims
// it by stamping the clock file, so the processes that poll share one run
// per TidyEvery.
func TidyDue(home string, now time.Time) bool {
	p := filepath.Join(home, "threads", "tidy.at")
	if fi, err := os.Stat(p); err == nil && now.Sub(fi.ModTime()) < TidyEvery {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return false
	}
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		return false
	}
	return os.Chtimes(p, now, now) == nil
}

// Tidy applies fleet's own pause, park and resurface to the threads under
// home and returns one line per change ("id: auto: …"). It stops at ctx's
// deadline; the next run carries on.
func Tidy(ctx context.Context, home string, now time.Time) ([]string, error) {
	return tidy(ctx, home, now, Load(), openStore(home))
}

func tidy(ctx context.Context, home string, now time.Time, cfg Config, s store) ([]string, error) {
	cfg = cfg.withDefaults()
	v, err := snapshot(ctx, home, now, cfg, s, false)
	if err != nil {
		return nil, err
	}
	var done []string
	for _, r := range tidyPlan(v, cfg, now) {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		if err := s.putThread(ctx, r); err != nil {
			return done, err
		}
		done = append(done, r.ID+": "+r.Reason)
	}
	return done, nil
}

// tidyPlan is the records Tidy writes for v; it is pure.
func tidyPlan(v View, cfg Config, now time.Time) []record {
	var out []record
	for _, t := range v.Threads {
		if !t.State.Open() || t.ID == v.Focus {
			continue
		}
		r := recordOf(t, now)
		idle := now.Sub(latest(t.Touched, t.mark))
		switch {
		case t.stored.Resting() && !t.State.Resting():
			// New activity lifted it; clear the stored pause or park.
			r.Reason = "auto: resurfaced: new activity"
			if len(t.Evidence) > 0 {
				e := t.Evidence[0]
				r.Reason += fmt.Sprintf(" (%s %s)", e.Kind, e.Ref)
			}
		case t.Live != "" || t.State == Parked:
			continue // someone is on it, or it is out of sight already
		case idle >= cfg.ParkAfter:
			r.State, r.Next = Parked, t.Next
			r.Reason = "auto: parked: no activity for " + days(idle)
		case t.State != Paused && idle >= cfg.PauseAfter:
			r.State, r.Next = Paused, t.Next
			r.Reason = "auto: paused: no activity for " + days(idle)
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

// days is d as "Nh" under two days, else "N days".
func days(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

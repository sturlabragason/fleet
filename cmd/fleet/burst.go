package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/ui"
)

// A burst is a stretch of focused work with no fixed length (ADR-248,
// Flowtime): start it, stop at a natural break, read what it got done.
// The watcher starts and stops bursts from the user's activity (ADR-271).

const burstUsage = "usage: fleet burst [start|status|stop|last]"

// burstState is home/burst.json. Start is the running burst's start, zero
// when none runs. Auto marks a burst the watcher started; only those end
// by themselves. Seen is the user's last activity the watcher acted on.
type burstState struct {
	Start time.Time `json:"start,omitzero"`
	Auto  bool      `json:"auto,omitempty"`
	Seen  time.Time `json:"seen,omitzero"`
}

func burstPath(home string) string     { return filepath.Join(home, "burst.json") }
func burstLastPath(home string) string { return filepath.Join(home, "burst-last.txt") }

func loadBurst(home string) burstState {
	var s burstState
	if b, err := os.ReadFile(burstPath(home)); err == nil {
		_ = json.Unmarshal(b, &s) // a broken file is no burst
	}
	return s
}

func saveBurst(home string, s burstState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode burst: %w", err)
	}
	if err := fsx.WriteFile(burstPath(home), b, 0o600); err != nil {
		return fmt.Errorf("write burst: %w", err)
	}
	return nil
}

// burstSince is when the running burst started; ok is false when none runs.
func burstSince(home string) (time.Time, bool) {
	s := loadBurst(home)
	return s.Start, !s.Start.IsZero()
}

// withBurstLock runs fn under a lock on burst.json, so the watcher and
// `fleet burst` never act on each other's stale read.
func withBurstLock(home string, fn func() error) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("burst home: %w", err)
	}
	lf, err := os.OpenFile(burstPath(home)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("burst lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("burst lock: %w", err)
	}
	defer sysx.Unlock(lf)
	return fn()
}

// endBurst records no burst running, seen at end, then builds the summary
// of start..end and keeps it for `fleet burst last`. An error means the
// burst still runs; failing to keep the summary is only logged.
func endBurst(f *fleet.Fleet, start, end time.Time) (string, error) {
	if err := saveBurst(f.Home, burstState{Seen: end}); err != nil {
		return "", err
	}
	sum := recall.Burst(recall.BurstOpts{Home: f.Home, Start: start, End: end, Board: recall.FromBoard(f.Store.Load())})
	if err := fsx.WriteFile(burstLastPath(f.Home), []byte(sum), 0o600); err != nil {
		logx.For("burst").Warn("keep summary", "err", err)
	}
	return sum, nil
}

func cmdBurst(f *fleet.Fleet, args []string) error {
	op := "start"
	if len(args) > 0 {
		op = args[0]
	}
	if len(args) > 1 {
		return errors.New(burstUsage)
	}
	return withBurstLock(f.Home, func() error { return burstOp(f, op, time.Now()) })
}

func burstOp(f *fleet.Fleet, op string, now time.Time) error {
	st := loadBurst(f.Home)
	running := !st.Start.IsZero()
	switch op {
	case "start":
		if running {
			fmt.Printf("burst running %s (since %s) · fleet burst stop ends it\n", recall.Elapsed(now.Sub(st.Start)), st.Start.Format("15:04"))
			return nil
		}
		if err := saveBurst(f.Home, burstState{Start: now, Seen: st.Seen}); err != nil {
			return fmt.Errorf("start burst: %w", err)
		}
		fmt.Printf("burst started %s · no timer, stop when you reach a natural break: fleet burst stop\n", now.Format("15:04"))
	case "status":
		if !running {
			fmt.Println("no burst running · fleet burst starts one")
			return nil
		}
		fmt.Printf("burst %s (since %s)\n", recall.Elapsed(now.Sub(st.Start)), st.Start.Format("15:04"))
	case "stop":
		if !running {
			return errors.New("no burst running · fleet burst starts one")
		}
		sum, err := endBurst(f, st.Start, now)
		if err != nil {
			return fmt.Errorf("stop burst: %w", err)
		}
		fmt.Print(sum)
	case "last":
		b, err := os.ReadFile(burstLastPath(f.Home))
		if errors.Is(err, fs.ErrNotExist) {
			return errors.New("no burst has ended yet")
		}
		if err != nil {
			return fmt.Errorf("read last burst: %w", err)
		}
		fmt.Print(string(b))
	default:
		return errors.New(burstUsage)
	}
	return nil
}

// The running burst counts up in the overview header through the
// extension seam (DESIGN §15); the poll reads one small file.
func init() {
	var since time.Time
	ui.Register(ui.Extension{
		Name: "burst",
		Poll: func(ui.Backend) any {
			t, _ := burstSince(logx.Home())
			return t
		},
		Apply: func(_ *ui.Model, v any) { since, _ = v.(time.Time) },
		Badge: func(*ui.Model) string {
			if since.IsZero() {
				return ""
			}
			return "  burst " + recall.Elapsed(time.Since(since))
		},
	})
}

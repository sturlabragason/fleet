package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/ui"
)

// A burst is a stretch of focused work with no fixed length (ADR-248,
// Flowtime): start it, stop at a natural break, read what it got done.

const burstUsage = "usage: fleet burst [start|status|stop]"

type burstState struct {
	Start time.Time `json:"start"`
}

func burstPath(home string) string { return filepath.Join(home, "burst.json") }

// burstSince is when the running burst started; ok is false when none runs.
func burstSince(home string) (time.Time, bool) {
	b, err := os.ReadFile(burstPath(home))
	if err != nil {
		return time.Time{}, false
	}
	var s burstState
	if json.Unmarshal(b, &s) != nil || s.Start.IsZero() {
		return time.Time{}, false
	}
	return s.Start, true
}

func cmdBurst(f *fleet.Fleet, args []string) error {
	op := "start"
	if len(args) > 0 {
		op = args[0]
	}
	if len(args) > 1 {
		return errors.New(burstUsage)
	}
	now := time.Now()
	start, running := burstSince(f.Home)
	switch op {
	case "start":
		if running {
			fmt.Printf("burst running %s (since %s) · fleet burst stop ends it\n", recall.Elapsed(now.Sub(start)), start.Format("15:04"))
			return nil
		}
		b, _ := json.Marshal(burstState{Start: now})
		if err := fsx.WriteFile(burstPath(f.Home), b, 0o600); err != nil {
			return fmt.Errorf("start burst: %w", err)
		}
		fmt.Printf("burst started %s · no timer, stop when you reach a natural break: fleet burst stop\n", now.Format("15:04"))
	case "status":
		if !running {
			fmt.Println("no burst running · fleet burst starts one")
			return nil
		}
		fmt.Printf("burst %s (since %s)\n", recall.Elapsed(now.Sub(start)), start.Format("15:04"))
	case "stop":
		if !running {
			return errors.New("no burst running · fleet burst starts one")
		}
		if err := os.Remove(burstPath(f.Home)); err != nil {
			return fmt.Errorf("stop burst: %w", err)
		}
		fmt.Print(recall.Burst(recall.BurstOpts{Home: f.Home, Start: start, End: now, Board: recall.FromBoard(f.Store.Load())}))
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

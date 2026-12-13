package main

import (
	"context"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/pomodoro"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/wall"
)

// The pomodoro (ADR-286) is a fixed-length focus timer in its own side
// pane tile (ADR-336); `fleet pomodoro <op>` drives it and the watcher announces each
// phase change with a notice and a bell. Its state lives in home/pomodoro.json.

const (
	pomodoroPoll = 2 * time.Second
	pomodoroFrom = "pomodoro" // the sender the admiral sees
)

// soundSpec plays the pomodoro's bell; the first player found wins.
var soundSpec = companion.Register(companion.Spec{
	Name:    "sound",
	Bins:    []string{"paplay", "pw-play", "aplay"},
	Env:     []string{"FLEET_SOUND"},
	Feature: "the pomodoro's bell at a phase change",
	Hint:    "install pulseaudio-utils (paplay), pipewire (pw-play) or alsa-utils (aplay)",
})

func init() { fleetCmds["pomodoro"] = cmdPomodoro }

func cmdPomodoro(f *fleet.Fleet, args []string) error {
	op := "status"
	if len(args) > 0 {
		op = args[0]
	}
	if len(args) > 1 {
		return pomodoro.ErrOp
	}
	msg, err := pomodoroOp(context.Background(), f, op)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// pomodoroOp runs op on the timer, for the CLI and the panels side pane's
// buttons (ADR-286); toggle and ready resolve as pomodoro.Resolve says. msg
// says where the timer is after it.
func pomodoroOp(ctx context.Context, f *fleet.Fleet, op string) (string, error) {
	c, err := pomodoro.LoadConfig()
	if err != nil {
		logx.For("pomodoro").Warn("config", "err", err) // the defaults still apply
	}
	now := time.Now()
	var msg, line string
	var phase pomodoro.Phase
	if err := pomodoro.Update(f.Home, func(s pomodoro.State) (pomodoro.State, error) {
		// A phase that ran out before this op is announced here, since
		// saving it leaves the watcher nothing to announce.
		s, line = advance(c, s, now)
		op = pomodoro.Resolve(op, s)
		var err error
		s, msg, err = pomodoro.Do(c, s, op, now)
		phase = s.Phase
		return s, err
	}); err != nil {
		return "", fmt.Errorf("pomodoro %s: %w", op, err)
	}
	if line != "" {
		announcePhase(ctx, f, c, line)
	}
	if op == "start" {
		msg += pomodoroStarted(f, now, phase == pomodoro.Focus) // a break gets no burst
	}
	return msg, nil
}

// pomodoroStarted opens the pomodoro's side pane tile (ADR-336) and, for
// a focus when no burst runs, starts one the watcher ends from activity as
// usual (ADR-271), so a pomodoro's focus also gets a burst summary.
// Failures only log: the timer runs either way.
func pomodoroStarted(f *fleet.Fleet, now time.Time, focus bool) string {
	log := logx.For("pomodoro")
	note := ""
	if msg, opened, err := sidepane.Ensure(f.T, wall.New(f.T, fleet.Session), fleet.Session, f.Exe, sidepane.PomodoroView); err != nil {
		log.Warn("open pomodoro side pane", "err", err)
	} else if opened {
		note = " (" + msg + ")"
	}
	if !focus {
		return note
	}
	err := withBurstLock(f.Home, func() error {
		st := loadBurst(f.Home)
		if !st.Start.IsZero() {
			return nil
		}
		note += " · burst started"
		return saveBurst(f.Home, burstState{Start: now, Auto: true, Seen: now})
	})
	if err != nil {
		log.Warn("start burst", "err", err)
	}
	return note
}

func startPomodoro(ctx context.Context, f *fleet.Fleet) {
	go func() {
		t := time.NewTicker(pomodoroPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				pomodoroTick(ctx, f, now)
			}
		}
	}()
}

// pomodoroTick moves the saved timer past any phase that ended and
// announces the new one.
func pomodoroTick(ctx context.Context, f *fleet.Fleet, now time.Time) {
	if !pomodoro.Load(f.Home).Running() {
		return
	}
	log := logx.For("pomodoro")
	c, err := pomodoro.LoadConfig()
	if err != nil {
		log.Warn("config", "err", err)
	}
	var line string
	err = pomodoro.Update(f.Home, func(s pomodoro.State) (pomodoro.State, error) {
		s, line = advance(c, s, now)
		return s, nil
	})
	if err != nil {
		log.Warn("tick", "err", err) // not saved: the next tick announces it
		return
	}
	if line != "" {
		announcePhase(ctx, f, c, line)
	}
}

// advance is pomodoro.Advance with the line a phase change says, "" for none.
func advance(c pomodoro.Config, s pomodoro.State, now time.Time) (pomodoro.State, string) {
	s, changed := pomodoro.Advance(c, s, now)
	if !changed {
		return s, ""
	}
	return s, pomodoro.Announce(c, s)
}

// announcePhase says a phase change on the desktop, where a critical notice
// stays until dismissed (freedesktop urgency 2), to the main admiral, and
// with the bell when [pomodoro] sound is on.
func announcePhase(ctx context.Context, f *fleet.Fleet, c pomodoro.Config, line string) {
	log := logx.For("pomodoro")
	log.Info("phase change", "line", line)
	notify(ctx, "fleet pomodoro", line, "--urgency=critical")
	if ctx.Err() == nil && supervisor.Exists(f.Home, board.Main) {
		if err := f.ReportToAdmiral(mail.BoxOf(board.Main), pomodoroFrom, "progress", line); err != nil {
			log.Warn("report", "err", err)
		}
	}
	if c.Sound {
		chime(ctx, f.Home)
	}
}

// chime plays the bell and waits for it; with no player, or none that
// works, it stays quiet and only logs.
func chime(ctx context.Context, home string) {
	t, err := companion.Find(soundSpec)
	if err != nil {
		return
	}
	p, err := pomodoro.BellFile(home)
	if err != nil {
		logx.For("pomodoro").Warn("bell", "err", err)
		return
	}
	if _, err := t.Run(ctx, companion.Opts{Timeout: 10 * time.Second}, p); err != nil {
		logx.For("pomodoro").Debug("bell", "err", err)
	}
}

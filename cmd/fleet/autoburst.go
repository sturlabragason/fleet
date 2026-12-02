package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Bursts start and stop by themselves (ADR-271): the watcher looks at the
// user's last activity once a minute. Activity after a quiet gap starts a
// burst at that moment; a burst it started ends after the same gap with no
// activity, at the last activity, and its summary goes to the admiral as
// one report from "burst". Nothing is shown or asked of the user.

const (
	burstPoll = time.Minute
	burstFrom = "burst" // the sender the admiral sees
)

func startAutoBurst(ctx context.Context, f *fleet.Fleet) {
	go func() {
		t := time.NewTicker(burstPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				autoBurst(ctx, f, now)
			}
		}
	}()
}

// autoBurst is one pass: read the config and the activity, act on it.
func autoBurst(ctx context.Context, f *fleet.Fleet, now time.Time) {
	log := logx.For("burst")
	on, gap, err := prefs.LoadAutoBurst()
	if err != nil {
		log.Warn("config", "err", err) // the defaults still apply
	}
	if !on {
		return
	}
	clients, _ := f.T.Run("list-clients", "-F", "#{client_activity}") // no server: no clients
	last := userActivity(f.Home, clients)
	var sum string
	err = withBurstLock(f.Home, func() error {
		st := loadBurst(f.Home)
		next, act := burstTick(st, last, now, gap)
		switch act {
		case burstStarted, burstSeen:
			return saveBurst(f.Home, next)
		case burstEnded:
			var err error
			sum, err = endBurst(f, st.Start, next.Seen)
			return err
		}
		return nil
	})
	if err != nil {
		log.Warn("pass", "err", err)
		return
	}
	// Reported outside the lock, once: the burst is already recorded ended.
	if sum != "" && ctx.Err() == nil && supervisor.Exists(f.Home, board.Main) {
		if err := f.ReportToAdmiral(mail.BoxOf(board.Main), burstFrom, "progress", sum); err != nil {
			log.Warn("report", "err", err)
		}
	}
}

type burstAct int

const (
	burstNone burstAct = iota
	burstStarted
	burstEnded // next.Seen is the end
	burstSeen  // only next.Seen moved
)

// burstTick decides one pass from the state, the user's last activity
// and now. A burst started by hand (not Auto) ends only by hand. Seen
// moves while no burst runs and the user is active within gap of it, so
// activity right after a hand stop starts nothing until a real gap.
func burstTick(st burstState, last, now time.Time, gap time.Duration) (burstState, burstAct) {
	if !st.Start.IsZero() {
		end := last
		if end.Before(st.Start) {
			end = st.Start
		}
		if st.Auto && now.Sub(end) >= gap {
			return burstState{Seen: end}, burstEnded
		}
		return st, burstNone
	}
	if last.IsZero() || !last.After(st.Seen) || now.Sub(last) >= gap {
		return st, burstNone
	}
	if st.Seen.IsZero() || last.Sub(st.Seen) >= gap {
		return burstState{Start: last, Auto: true, Seen: last}, burstStarted
	}
	return burstState{Seen: last}, burstSeen
}

// userActivity is the newest sign of the user fleet already records: a
// key press in any fleet pane (tmux client_activity, which fleet's own
// send-keys do not touch; clients is list-clients output), a pane focus
// (lastlook.json, ADR-246), a capture (capture.log, ADR-250) and a deck
// answer or skip (deck.json).
func userActivity(home, clients string) time.Time {
	var last time.Time
	see := func(t time.Time) {
		if t.After(last) {
			last = t
		}
	}
	for l := range strings.Lines(clients) {
		if s, err := strconv.ParseInt(strings.TrimSpace(l), 10, 64); err == nil && s > 0 {
			see(time.Unix(s, 0))
		}
	}
	if looks, err := fleet.LastLooks(home); err == nil {
		for _, t := range looks {
			see(t)
		}
	}
	if fi, err := os.Stat(capturePath(home)); err == nil {
		see(fi.ModTime())
	}
	if st, err := deck.Load(home); err == nil {
		for _, m := range []map[string]time.Time{st.Answered, st.Skipped} {
			for _, t := range m {
				see(t)
			}
		}
	}
	return last
}

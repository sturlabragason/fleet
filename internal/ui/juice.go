package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
)

// Landing juice (ADR-247): when an agent's work lands -- fleet merge put
// its branch on main, or its done-check passed -- its tile flashes for a
// few housekeeping ticks, the header counts the agents landed today and,
// when [defaults] landing_sound is set, a sound plays. Everything comes
// from events.jsonl, read incrementally on the poll goroutine.

// flashTicks is how many 1 s housekeeping ticks a landing flash lasts.
const flashTicks = 3

// soundGap is the least time between two landing sounds.
const soundGap = 2 * time.Second

// SoundSpec is the player for the landing sound.
var SoundSpec = companion.Register(companion.Spec{
	Name:    "sound",
	Bins:    []string{"pw-play", "paplay"},
	Env:     []string{"FLEET_SOUND"},
	Feature: "the landing sound ([defaults] landing_sound, off by default)",
	Hint:    "ships with PipeWire (pw-play) or PulseAudio (paplay)",
})

// PlaySound plays file with the sound companion. A missing player or file
// is logged and stays silent: the sound is a nicety.
func PlaySound(ctx context.Context, file string) {
	t, err := companion.Find(SoundSpec)
	if err != nil {
		logx.For("ui").Debug("no landing sound", "err", err)
		return
	}
	if _, err := t.Run(ctx, companion.Opts{Timeout: 10 * time.Second}, file); err != nil {
		logx.For("ui").Debug("landing sound failed", "file", file, "err", err)
	}
}

// eventTail reads events.jsonl from where it left off. Only the poll
// goroutine touches it; polls never overlap (the next is scheduled when
// the last one's agentsMsg arrives).
type eventTail struct {
	store *board.Store
	off   int64
	read  bool // the first read, the file so far, is done
}

// eventBatch is what one read found: the landings and, per agent, the
// newest event (the radar's activity).
type eventBatch struct {
	first   bool // the backlog read at start: counted, never flashed
	landed  []board.Event
	blocked []board.Event // failed done-checks: the ghost BLOCKED card
	touched map[string]time.Time
}

func (t *eventTail) next() eventBatch {
	if t == nil || t.store == nil {
		return eventBatch{}
	}
	evs, off, err := t.store.TailEvents(t.off)
	if err != nil {
		logx.For("ui").Warn("events not read", "err", err)
		return eventBatch{}
	}
	b := eventBatch{first: !t.read, touched: map[string]time.Time{}}
	t.off, t.read = off, true
	for _, e := range evs {
		if landing(e) {
			b.landed = append(b.landed, e)
		}
		if e.Kind == board.KindDoneCheck && strings.HasPrefix(e.Detail, "fail") {
			b.blocked = append(b.blocked, e)
		}
		if e.Time.After(b.touched[e.Agent]) {
			b.touched[e.Agent] = e.Time
		}
	}
	return b
}

// landing is whether e is an agent's work landing.
func landing(e board.Event) bool {
	return e.Kind == board.KindMerge || e.Kind == board.KindDoneCheck && strings.HasPrefix(e.Detail, "pass")
}

// juice is the overview's landing state, kept on the Model.
type juice struct {
	tail    *eventTail
	day     string               // local date the landed set is for
	landed  map[string]bool      // agents landed today
	flash   map[string]int       // agent -> flash ticks left
	head    int                  // header counter flash ticks left
	touched map[string]time.Time // agent -> newest event seen
	sound   func()               // plays the landing sound; nil = off
	soundAt time.Time
}

// SetLandingSound turns the landing sound on: play is called, off the UI
// loop, at most once per soundGap. nil keeps it off.
func (m *Model) SetLandingSound(play func()) { m.juice.sound = play }

// applyEvents takes one poll's events: it counts today's landings and,
// unless the overview holds still or this is the start-up backlog, flashes
// the landed tiles and plays the sound.
func (m *Model) applyEvents(b eventBatch) tea.Cmd {
	m.eventCards(b)
	j, now := &m.juice, m.now()
	if day := now.Format(time.DateOnly); day != j.day {
		j.day, j.landed = day, map[string]bool{}
	}
	if j.touched == nil {
		j.touched = map[string]time.Time{}
	}
	for a, t := range b.touched {
		if t.After(j.touched[a]) {
			j.touched[a] = t
		}
	}
	fresh := false
	for _, e := range b.landed {
		if e.Time.In(now.Location()).Format(time.DateOnly) != j.day {
			continue
		}
		j.landed[e.Agent] = true
		if b.first || m.still {
			continue
		}
		if j.flash == nil {
			j.flash = map[string]int{}
		}
		j.flash[e.Agent], j.head, fresh = flashTicks, flashTicks, true
	}
	if !fresh || j.sound == nil || now.Sub(j.soundAt) < soundGap {
		return nil
	}
	j.soundAt = now
	play := j.sound
	return func() tea.Msg { play(); return nil }
}

// juiceTick counts the flashes down, once per housekeeping tick.
func (m *Model) juiceTick() {
	j := &m.juice
	for a, n := range j.flash {
		if n <= 1 {
			delete(j.flash, a)
		} else {
			j.flash[a] = n - 1
		}
	}
	j.head = max(j.head-1, 0)
}

// flashing is whether a's tile shows its landing flash.
func (m *Model) flashing(name string) bool { return m.juice.flash[name] > 0 }

// landedBadge is "· N landed today" for the header, "" at 0: grey, or bold
// in the working green while a landing flashes.
func (m *Model) landedBadge() string {
	n := len(m.juice.landed)
	if n == 0 || m.juice.day != m.now().Format(time.DateOnly) {
		return ""
	}
	st := lipgloss.NewStyle().Foreground(colIdle)
	if m.juice.head > 0 {
		st = lipgloss.NewStyle().Foreground(colWorking).Bold(true)
	}
	return st.Render(fmt.Sprintf("  · %d landed today", n))
}

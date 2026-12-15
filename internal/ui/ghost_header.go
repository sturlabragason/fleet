package ui

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/capacity"
)

// The ghost condition header (ADR-342): in place of the logo and the
// counts, one row says GREEN, AMBER or RED, the mission clock, the slots in
// use and the worst quota windows with their reset, then today's landed
// count. Badges and the key hint follow as in classic. It changes with the
// 1 s housekeeping tick and the poll; nothing else repaints it.

// GaugeBackend is a Backend that can fill the ghost header's gauges.
// Optional: without it the header shows no slots and no quotas.
type GaugeBackend interface {
	Gauges() Gauges
}

// Gauges is one read of the header's gauges.
type Gauges struct {
	Busy, Limit int                       // agents busy, the work lane's cap (0 = none)
	Meters      map[string]capacity.Meter // usage cache by account or profile
}

// gaugeEvery is how often the poll reads the gauges while ghost is on:
// the usage readers save at most every few minutes, so more is waste.
const gaugeEvery = 15 * time.Second

// Condition levels, in the order they win.
const (
	condGreen = iota
	condAmber
	condRed
)

var condWord = [...]string{"GREEN", "AMBER", "RED"}

// waitAmber is how long an agent may wait on you before the header goes
// AMBER.
const waitAmber = 5 * time.Minute

// gaugeQuotas is how many quota gauges the header draws, worst first.
const gaugeQuotas = 3

// quota is one meter's worst live window.
type quota struct {
	name  string
	used  float64
	reset time.Time
}

// ghostState is the ghost header's and title cards' state on the Model.
// Nothing in it is drawn unless m.style.Ghost.
type ghostState struct {
	start   time.Time // the mission clock's zero: the first poll
	gaugeAt time.Time // the last gauge read the poll asked for
	gauges  *Gauges
	levels  map[string]int // quota -> its capacity.Level at the last read
	cards   cardState
}

// gaugePoll is what the next poll reads for the gauges: nothing unless
// ghost is on, the backend has gauges and gaugeEvery has passed. It runs
// on the UI loop; the func it returns runs on the poll goroutine.
func (m *Model) gaugePoll() func(Backend) *Gauges {
	g := &m.ghost
	if !m.style.Ghost || m.now().Sub(g.gaugeAt) < gaugeEvery {
		return func(Backend) *Gauges { return nil }
	}
	g.gaugeAt = m.now()
	return func(be Backend) *Gauges {
		if gb, ok := be.(GaugeBackend); ok {
			r := gb.Gauges()
			return &r
		}
		return nil
	}
}

// applyGauges takes a poll's gauges and starts the mission clock. A quota
// window that crosses 95 % since the last read queues a QUOTA card.
func (m *Model) applyGauges(r *Gauges) {
	g := &m.ghost
	if g.start.IsZero() {
		g.start = m.now()
	}
	if r == nil {
		return
	}
	old := g.levels
	g.gauges, g.levels = r, map[string]int{}
	for _, q := range quotas(r.Meters, m.now()) {
		lv := capacity.Level(q.used)
		g.levels[q.name] = lv
		if old != nil && lv == 2 && old[q.name] < 2 {
			m.queueCard(cardQuota, fmt.Sprintf("%s %.0f%% · resets in %s", q.name, q.used, cmp.Or(capacity.Left(q.reset, m.now()), "?")), "")
		}
	}
}

// quotas is each meter's worst window that has not reset yet, worst first.
func quotas(meters map[string]capacity.Meter, now time.Time) []quota {
	var out []quota
	for _, name := range slices.Sorted(maps.Keys(meters)) {
		best := quota{used: -1}
		for _, w := range meters[name].Windows {
			if !w.Reset.IsZero() && w.Reset.Before(now) {
				continue // that window has reset: its reading is old
			}
			if w.Used > best.used {
				label := name + " " + w.Kind
				if w.Group != "" {
					label = name + " " + w.Group + " " + w.Kind
				}
				best = quota{name: label, used: w.Used, reset: w.Reset}
			}
		}
		if best.used >= 0 {
			out = append(out, best)
		}
	}
	slices.SortStableFunc(out, func(a, b quota) int { return cmp.Compare(b.used, a.used) })
	return out
}

// condition is the wall's condition: RED on any error or a quota at 95 %
// or more, AMBER when an agent has waited on you over 5 min or a quota is
// at 80 % or more, else GREEN.
func condition(agents []*board.Agent, qs []quota, now time.Time) int {
	c := condGreen
	for _, q := range qs {
		c = max(c, capacity.Level(q.used))
	}
	for _, a := range agents {
		switch {
		case a.Shown() == "error" || a.Shown() == "stuck":
			return condRed
		case a.OpenAsk() && now.Sub(a.Report.At) > waitAmber,
			a.Shown() == "waiting" && !a.StatusSince.IsZero() && now.Sub(a.StatusSince) > waitAmber:
			c = max(c, condAmber)
		}
	}
	return c
}

// condColor is a condition's colour: the state roles it borrows.
func condColor(c int) lipgloss.Style {
	st := lipgloss.NewStyle()
	switch c {
	case condRed:
		return st.Foreground(colError)
	case condAmber:
		return st.Foreground(colWaitA)
	}
	return st.Foreground(colWorking)
}

// ghostLead is the ghost header up to the badges: the condition plate,
// the mission clock, the slots and the quota gauges, then a title card's
// one-line notice under reduced motion.
func (m *Model) ghostLead() string {
	now := m.now()
	var qs []quota
	g := m.ghost.gauges
	if g != nil {
		qs = quotas(g.Meters, now)
	}
	c := condition(m.agents, qs, now)
	dim := lipgloss.NewStyle().Foreground(colIdle)
	parts := []string{condColor(c).Reverse(true).Bold(true).Render(" " + condWord[c] + " ")}
	if !m.ghost.start.IsZero() {
		d := now.Sub(m.ghost.start)
		parts = append(parts, dim.Render("T+")+fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60))
	}
	if g != nil {
		s := fmt.Sprint(g.Busy)
		if g.Limit > 0 {
			s += fmt.Sprintf("/%d", g.Limit)
		}
		parts = append(parts, dim.Render("SLOTS ")+s)
	}
	for _, q := range qs[:min(len(qs), gaugeQuotas)] {
		parts = append(parts, quotaGauge(q, now))
	}
	if n := m.ghost.cards.notice; n != nil {
		parts = append(parts, condColor(n.cond()).Bold(true).Render(n.text()))
	}
	return " " + strings.Join(parts, "  ")
}

// quotaGauge is "claude 5h █████░░░ 82% ↻1h12m", coloured by its level.
func quotaGauge(q quota, now time.Time) string {
	const cells = 5
	full := min(int(math.Round(q.used/100*cells)), cells)
	st := condColor(capacity.Level(q.used))
	s := lipgloss.NewStyle().Foreground(colIdle).Render(q.name+" ") +
		st.Render(strings.Repeat("█", max(full, 0))+strings.Repeat("░", cells-max(full, 0))) +
		st.Render(fmt.Sprintf(" %.0f%%", q.used))
	if l := capacity.Left(q.reset, now); l != "" {
		s += lipgloss.NewStyle().Foreground(colIdle).Render(" ↻" + l)
	}
	return s
}

// ghostLanded is the landed count in ghost: "◆ N LANDED", bold while a
// landing flashes, "" at 0.
func (m *Model) ghostLanded() string {
	n := len(m.juice.landed)
	if n == 0 || m.juice.day != m.now().Format(time.DateOnly) {
		return ""
	}
	st := lipgloss.NewStyle().Foreground(colIdle)
	if m.juice.head > 0 {
		st = lipgloss.NewStyle().Foreground(colWorking).Bold(true)
	}
	return st.Render(fmt.Sprintf("  ◆ %d LANDED", n))
}

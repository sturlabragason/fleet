package fleet

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/tools"
)

// Account capacity (DESIGN §7f, ADR-218). One gate, internal/capacity,
// decides for spawn, the queue, wake and route steering; this file feeds it
// (limits seen on screens and in session files, usage readings) and acts on
// a hit limit: the agent shows "limited", the admiral hears once per
// episode, and the agent gets a continue after the reset if its tool did
// not resume by itself.

// LimitResumeText is what an agent still stopped after its reset is sent.
const LimitResumeText = "[fleet] Your usage limit reset at %s; continue where you left off."

// usageEvery is how often the resident poll reads the accounts' usage.
// PROPOSED by us: ai-usagebar asks the vendor, so not every poll.
const usageEvery = 5 * time.Minute

// limitLines is how many screen lines from the bottom a limit notice may be.
const limitLines = 12

// capacityGate is the account gate for now, without the board counted.
func (f *Fleet) capacityGate(now time.Time) *capacity.Gate {
	g := capacity.New(now, f.livePrefs().Accounts(), f.Profiles, capacity.Load(f.Home))
	for name, p := range f.Profiles {
		p.Env = f.agentEnv(name, p)
		if p.ClaudeLoggedOut(now) {
			g.LoggedOut(name)
		}
	}
	return g
}

// gateNow is capacityGate with the current board counted.
func (f *Fleet) gateNow() *capacity.Gate {
	g := f.capacityGate(time.Now())
	g.Count(f.Store.Load().Agents)
	return g
}

// AccountLines is one headroom line per configured or limited account,
// for fleet_status.
func (f *Fleet) AccountLines() []string { return f.gateNow().Lines() }

// AccountHeld reports whether a profile's account takes no agent now, and why.
func (f *Fleet) AccountHeld(profile string) (string, bool) { return f.gateNow().Held(profile) }

// AccountNote is the headroom of a profile's account for a spawn reply,
// "" when the account is neither configured nor limited.
func (f *Fleet) AccountNote(profile string) string {
	g := f.gateNow()
	acct := g.Account(profile)
	if _, ok := f.livePrefs().Accounts()[acct]; !ok {
		if _, held := g.Held(profile); !held {
			return ""
		}
	}
	return "; " + g.Headroom(acct)
}

// SteerProfile picks the profile a routed spawn runs on: profile while its account
// admits, else the first fallback whose account does. note says what
// happened, "" when nothing did.
func (f *Fleet) SteerProfile(profile string, fallback []string) (string, string) {
	g := f.gateNow()
	why, held := g.Held(profile)
	if !held {
		return profile, ""
	}
	for _, p := range fallback {
		if _, ok := f.Profiles[p]; !ok || p == profile {
			continue
		}
		if _, h := g.Held(p); !h {
			return p, fmt.Sprintf(" — steered from %s to %s: %s", profile, p, why)
		}
	}
	return profile, ""
}

// screenLimit notes a usage-limit notice at the bottom of a Claude screen.
// The notice stays on screen after the tool resumed, and its clock time
// reads as the next day's reset then, so only a reset within one window
// ahead counts, and not the last episode's clock time on a later day.
func screenLimit(a *board.Agent, p tools.Profile, text string, now time.Time) {
	if p.Family() != tools.FamilyClaude {
		return
	}
	u, ok := capacity.ParseLimitText(strings.Join(status.Tail(text, limitLines), "\n"), now)
	if !ok || !u.After(now) || u.Sub(now) > capacity.ScreenAhead {
		return
	}
	if d := u.Sub(a.LimitResumed); !a.LimitResumed.IsZero() && d > 0 && d%(24*time.Hour) == 0 {
		return
	}
	a.LimitUntil = u
}

// sessionLimit notes a usage limit the agent's session file records. It
// reads the file only where it grew since the last poll.
func (f *Fleet) sessionLimit(a *board.Agent, next string, now time.Time) {
	if next == string(status.Working) || f.Profiles[a.Profile].Family() != tools.FamilyClaude || a.SessionID == "" {
		return
	}
	if sp, ok := f.SpendOf(a); ok && sp.Limit != nil && sp.Limit.Until.After(now) {
		a.LimitUntil = sp.Limit.Until
	}
}

// limitStatus is next for an agent that hit a usage limit: "limited" from
// the hit until ResumeGrace after the reset, unless it works (its tool
// resumed, or the user moved it to another account). Work after the reset
// ends the episode for the agent.
func limitStatus(a *board.Agent, next string, now time.Time) string {
	if a.LimitUntil.IsZero() {
		return next
	}
	switch status.Status(next) {
	case status.Working:
		if now.After(a.LimitUntil) {
			a.LimitUntil, a.LimitResumed = time.Time{}, a.LimitUntil
		}
		return next
	case status.Idle, status.Error, status.Stuck, status.Unknown, status.Limited:
		if now.Before(a.LimitUntil.Add(capacity.ResumeGrace)) {
			a.Stuck = nil
			a.LastLine = "limited until " + a.LimitUntil.Format("15:04")
			return string(status.Limited)
		}
	}
	return next
}

// dueResume reports whether a limited agent is still stopped past its
// reset and the grace, and has had no continue for this reset.
func dueResume(a *board.Agent, next string, now time.Time) bool {
	u := a.LimitUntil
	return !u.IsZero() && next == string(status.Idle) && now.After(u.Add(capacity.ResumeGrace)) &&
		now.Sub(u) < capacity.ResumeMax && !a.LimitResumed.Equal(u)
}

// resumeLimited sends each agent its continue.
func (f *Fleet) resumeLimited(names []string, until map[string]time.Time) {
	for _, n := range names {
		if err := f.Send(n, fmt.Sprintf(LimitResumeText, until[n].Format("15:04"))); err != nil {
			logx.For("capacity").Warn("continue after limit not sent", "agent", n, "err", err)
			continue
		}
		logx.For("capacity").Info("continue after limit", "agent", n, "reset", until[n])
	}
}

// tellLimits records the accounts whose agents are limited in the shared
// state, so the gate holds them after those agents close, and tells the
// owning admiral once per episode.
func (f *Fleet) tellLimits(as []*board.Agent, now time.Time) {
	byAcct := map[string][]*board.Agent{}
	cfg := f.livePrefs().Accounts()
	for _, a := range as {
		if a.LimitUntil.After(now) {
			acct := capacity.Of(a.Profile, f.Profiles[a.Profile], cfg)
			byAcct[acct] = append(byAcct[acct], a)
		}
	}
	if len(byAcct) == 0 {
		return
	}
	var tell []string
	err := capacity.Update(f.Home, func(st *capacity.State) bool {
		if st.Limited == nil {
			st.Limited = map[string]capacity.Episode{}
		}
		changed := false
		for acct, ags := range byAcct {
			e := st.Limited[acct]
			for _, a := range ags {
				if a.LimitUntil.After(e.Until) {
					e.Until, changed = a.LimitUntil, true
				}
			}
			if !e.Told.Equal(e.Until) {
				e.Told, changed = e.Until, true
				tell = append(tell, acct)
			}
			st.Limited[acct] = e
		}
		for acct, e := range st.Limited {
			if now.Sub(e.Until) > capacity.ResumeMax {
				delete(st.Limited, acct)
				changed = true
			}
		}
		return changed
	})
	if err != nil {
		logx.For("capacity").Warn("limit not recorded", "err", err)
		return
	}
	for _, acct := range tell {
		ags := byAcct[acct]
		names := make([]string, len(ags))
		for i, a := range ags {
			names[i] = a.Name
		}
		slices.Sort(names)
		logx.For("capacity").Info("account limited", "account", acct, "until", ags[0].LimitUntil, "agents", names)
		f.tellAdmiralBox(f.AdmiralBoxOf(names[0]), fmt.Sprintf("account %s hit its usage limit; resets %s. Limited: %s. New spawns on it queue (or steer to a route fallback) until then; fleet sends a continue after the reset if the tool doesn't resume by itself.",
			acct, ags[0].LimitUntil.Format("15:04"), strings.Join(names, ", ")))
	}
}

// readUsage refreshes the usage readings of the accounts that name an
// ai-usagebar entry, once per usageEvery across every fleet process, then
// the other [burn] profiles' meters (usage_meters.go). It runs companions,
// so the poll starts it in a goroutine.
func (f *Fleet) readUsage(now time.Time) {
	defer f.readMeters(now)
	accts := map[string]prefs.Account{}
	for n, c := range f.livePrefs().Accounts() {
		if c.UsageBar != "" {
			accts[n] = c
		}
	}
	if len(accts) == 0 {
		return
	}
	if ok, _ := f.claimStamp("capacity-usage", now, usageEvery); !ok {
		return
	}
	got := map[string]capacity.Reading{}
	meters := map[string]capacity.Meter{}
	for n, c := range accts {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		q := burn.UsageBarReader{}.Read(ctx, n, prefs.BurnProfile{Account: c.UsageBar}, nil)
		cancel()
		if m, ok := meterOf(q, now); ok {
			meters[n] = m
		}
		w, ok := q.PrimaryWindow("5h")
		if !q.Available || !ok || w.Kind != "5h" {
			logx.For("capacity").Debug("no 5h reading", "account", n, "err", q.Error)
			continue
		}
		got[n] = capacity.Reading{Used: 100 - w.RemainingPct, Reset: w.ResetAt, At: now}
	}
	f.saveUsage(got, meters)
}

// saveUsage merges 5-hour readings and meters into the capacity state.
func (f *Fleet) saveUsage(got map[string]capacity.Reading, meters map[string]capacity.Meter) {
	if len(got) == 0 && len(meters) == 0 {
		return
	}
	if err := capacity.Update(f.Home, func(st *capacity.State) bool {
		if st.Usage == nil {
			st.Usage = map[string]capacity.Reading{}
		}
		if st.Meters == nil {
			st.Meters = map[string]capacity.Meter{}
		}
		maps.Copy(st.Usage, got)
		maps.Copy(st.Meters, meters)
		return true
	}); err != nil {
		logx.For("capacity").Warn("usage reading not saved", "err", err)
	}
}

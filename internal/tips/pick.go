package tips

import (
	"slices"
	"time"
)

// Config is the [tips] section of config.toml.
type Config struct {
	Off   bool          // enabled = false
	Every time.Duration // least time between two tips going up
	Show  time.Duration // how long one stays up
}

// DefaultConfig: a tip at most every 30 minutes, up for 10.
func DefaultConfig() Config { return Config{Every: 30 * time.Minute, Show: 10 * time.Minute} }

// Signals is what fleet sees that can make a tip timely.
type Signals struct {
	OpenAsks  int           // agents whose question or block nobody answered
	OldestAsk time.Duration // age of the oldest of them
	Broken    string        // an agent whose last turn ended in error or stuck
	Live      int           // agents on the board
	Agent     string        // an agent on the board, to fill {agent} with a real name
	Phone     bool          // the user reads fleet web on a phone
	// PanelsClosed: the panels side pane, on by default (ADR-335), is not
	// in the side column.
	PanelsClosed bool
}

// triggers are the conditions a tip's Trigger names.
var triggers = map[string]func(Signals) bool{
	"asks":     func(s Signals) bool { return s.OpenAsks >= 3 },
	"oldask":   func(s Signals) bool { return s.OpenAsks > 0 && s.OldestAsk >= 2*time.Hour },
	"broken":   func(s Signals) bool { return s.Broken != "" },
	"busy":     func(s Signals) bool { return s.Live >= 8 },
	"phone":    func(s Signals) bool { return s.Phone },
	"nopanels": func(s Signals) bool { return s.PanelsClosed },
}

// Repeat gaps: a timely tip comes back after a day while it still applies,
// a rotation tip after a week.
const (
	triggeredRepeat = 24 * time.Hour
	rotationRepeat  = 7 * 24 * time.Hour
)

// Fired reports whether the tip's trigger holds for sig.
func (t Tip) Fired(sig Signals) bool {
	f := triggers[t.Trigger]
	return f != nil && f(sig)
}

// Choose updates st for now and returns the tip on show, if any: the
// current one while it is up, else, once cfg.Every has passed, the first
// fired tip, else the rotation tip shown longest ago. Hidden tips and tips
// whose feature is in used() are skipped. used is only called when a new
// tip is picked. It reports whether st changed.
func Choose(st *State, sig Signals, used func() map[string]bool, cfg Config, now time.Time) (Tip, bool, bool) {
	if cfg.Off {
		changed := st.Current != nil
		st.Current = nil
		return Tip{}, false, changed
	}
	if c := st.Current; c != nil {
		if t, ok := c.Tip(); ok && !st.Hidden[c.ID] && now.Sub(c.At) < cfg.Show {
			return t, true, false
		}
		st.Current = nil
		return Tip{}, false, true // a gap between two tips, even a timely one
	}
	if now.Sub(st.Last) < cfg.Every {
		return Tip{}, false, false
	}
	t, ok := pick(st, sig, used(), now)
	if !ok {
		return Tip{}, false, false
	}
	agent := sig.Agent
	if t.Trigger == "broken" {
		agent = sig.Broken
	}
	st.Current = &Current{ID: t.ID, Agent: agent, At: now}
	st.Shown[t.ID] = now
	st.Last = now
	return t.Fill(agent), true, true
}

func pick(st *State, sig Signals, used map[string]bool, now time.Time) (Tip, bool) {
	ok := func(t Tip, gap time.Duration) bool {
		return !st.Hidden[t.ID] && (t.Feature == "" || !used[t.Feature]) && now.Sub(st.Shown[t.ID]) >= gap
	}
	for _, t := range Catalogue {
		if t.Fired(sig) && ok(t, triggeredRepeat) {
			return t, true
		}
	}
	var cands []Tip
	for _, t := range Catalogue {
		// A timely tip whose signal is off would mislead out of context.
		if (t.Trigger == "" || t.Trigger == "asks" || t.Trigger == "busy") && ok(t, rotationRepeat) {
			cands = append(cands, t)
		}
	}
	if len(cands) == 0 {
		return Tip{}, false
	}
	// Stable: never-shown first, then shown longest ago, catalogue order on ties.
	slices.SortStableFunc(cands, func(a, b Tip) int { return st.Shown[a.ID].Compare(st.Shown[b.ID]) })
	return cands[0], true
}

// Next is Choose on the saved state, saving any change.
func Next(home string, sig Signals, cfg Config, now time.Time) (Tip, bool) {
	st := Load(home)
	used := func() map[string]bool { return st.AllUsed(home) }
	t, on, changed := Choose(st, sig, used, cfg, now)
	if changed {
		_ = st.Save(home) // advisory: the next poll tries again
	}
	return t, on
}

// Showing is the tip on show without picking one: for readers such as
// fleet web and fleet_brief, which never move the rotation.
func Showing(home string, cfg Config, now time.Time) (Tip, bool) {
	return Load(home).showing(cfg, now)
}

func (st *State) showing(cfg Config, now time.Time) (Tip, bool) {
	c := st.Current
	if cfg.Off || c == nil || st.Hidden[c.ID] || now.Sub(c.At) >= cfg.Show {
		return Tip{}, false
	}
	return c.Tip()
}

// ForWeb is the tip fleet web shows: the phone tip to a phone that has not
// found /phone yet, else the tip on show.
func ForWeb(home string, cfg Config, phone bool, now time.Time) (Tip, bool) {
	if cfg.Off {
		return Tip{}, false
	}
	if st := Load(home); phone && !st.Hidden["phone"] && st.Used["/phone"].IsZero() {
		return ByID("phone")
	}
	return Showing(home, cfg, now)
}

// ForAdmiral is the tip on show the first time the admiral is offered it,
// and marks it told, so a tip reaches the admiral once.
func ForAdmiral(home string, cfg Config, now time.Time) (Tip, bool) {
	st := Load(home)
	t, ok := st.showing(cfg, now)
	if !ok || st.Current.Told {
		return Tip{}, false
	}
	st.Current.Told = true
	if st.Save(home) != nil {
		return Tip{}, false
	}
	return t, true
}

// AdmiralLine is the line fleet appends to a wake or fleet_brief: the tip as
// something the user can say to the admiral next.
func AdmiralLine(t Tip) string {
	return "Tip for the user, pass on once if it fits: next time, " + t.Text()
}

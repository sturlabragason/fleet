package board

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Progress is an agent's own estimate of how far its task is (ADR-237): a
// percentage and, when it gave one, the clock time it expects to be done.
type Progress struct {
	Pct int       `json:"pct"`
	ETA time.Time `json:"eta,omitzero"`
	At  time.Time `json:"at"`
}

// progressCore is a "progress: 40% eta 13:15" line's start; the eta is
// optional and may be a clock time or a duration ("eta 25m", "eta 1h"). The
// prefix may repeat, as in a report read back with its kind in front
// ("progress: progress: 40%").
const progressCore = `(?i)^\s*[-*]?\s*(?:progress:\s*)+(\d{1,3})\s*%\s*(?:(?:eta:?|~)\s*(?:(\d{1,2}):(\d{2})|(\d+)\s*(m|min|h)))?`

// progressRe matches a progress line that may go on with what the agent is
// doing ("progress: 45% eta 14:15 — KOM-7 pipeline registered");
// progressOnlyRe one that is nothing else.
var (
	progressRe     = regexp.MustCompile(progressCore + `(?:[^\w%].*)?$`)
	progressOnlyRe = regexp.MustCompile(progressCore + `\s*$`)
)

// ParseProgress finds the first progress line in a report summary. A clock
// time more than an hour behind now is tomorrow's.
func ParseProgress(text string, now time.Time) (Progress, bool) {
	for l := range strings.SplitSeq(text, "\n") {
		m := progressRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		pct, _ := strconv.Atoi(m[1])
		p := Progress{Pct: min(pct, 100), At: now}
		switch {
		case m[2] != "":
			h, _ := strconv.Atoi(m[2])
			mi, _ := strconv.Atoi(m[3])
			if h < 24 && mi < 60 {
				p.ETA = time.Date(now.Year(), now.Month(), now.Day(), h, mi, 0, 0, now.Location())
				if p.ETA.Before(now.Add(-time.Hour)) {
					p.ETA = p.ETA.AddDate(0, 0, 1)
				}
			}
		case m[4] != "":
			n, _ := strconv.Atoi(m[4])
			unit := time.Minute
			if strings.EqualFold(m[5], "h") {
				unit = time.Hour
			}
			p.ETA = now.Add(time.Duration(n) * unit)
		}
		return p, true
	}
	return Progress{}, false
}

// SetProgress makes p the agent's latest progress line and adds it to its
// log for the run ledger (ADR-243).
func (a *Agent) SetProgress(p Progress) {
	a.Progress = &p
	a.ProgressLog = append(a.ProgressLog, p)
}

// OnlyProgress reports whether a summary is nothing but a progress line:
// such a report updates the bar and wakes nobody (ADR-237).
func OnlyProgress(text string) bool {
	t := strings.TrimSpace(text)
	return t != "" && !strings.Contains(t, "\n") && progressOnlyRe.MatchString(t)
}

// Bar is what the progress column draws for one agent, a leader's squad or
// a plan (ADR-237).
type Bar struct {
	Known bool      // false: nothing to draw (no done or progress report for the task)
	Pct   int       // 0-100
	ETA   time.Time // zero: none
	State string    // "done", "blocked" or "question" when that is where it stands
	Squad bool      // a leader's roll-up over its squad
}

// BarAt is the agent's bar: done is 100%; else its own latest progress line
// for the current task, unless a later progress report without one replaced
// it; else nothing, since fleet makes no guess of its own (ADR-243). An open
// blocked or question report sets State.
func (a *Agent) BarAt() Bar {
	r := a.Report
	start := a.taskStart()
	current := func(t time.Time) bool { return !t.Before(start) }
	if r != nil && r.State == "done" && current(r.At) {
		return Bar{Known: true, Pct: 100, State: "done"}
	}
	var b Bar
	if p := a.Progress; p != nil && current(p.At) && !superseded(p, r) {
		b = Bar{Known: true, Pct: p.Pct, ETA: p.ETA}
	}
	if a.OpenAsk() {
		b.State = r.State // kept on an unknown bar too, for a leader's roll-up
	}
	return b
}

// superseded reports whether r, a progress report later than p that did not
// carry its own progress line, replaced p: the agent's newest word on its
// work has no percent, as when an interactive agent's turn ends on a
// progress report (ADR-243 (f)). A question or blocked report keeps the bar,
// with its state.
func superseded(p *Progress, r *Report) bool {
	return r != nil && r.State == "progress" && r.At.After(p.At)
}

// taskStart is when the current task began: TaskAt, else creation.
func (a *Agent) taskStart() time.Time {
	if a.TaskAt.IsZero() {
		return a.Created
	}
	return a.TaskAt
}

// Rollup is the mean of bars, each unknown one counting as 0%, with the
// latest ETA. It is done only when every bar is; an open ask in any part
// shows (blocked before question).
func Rollup(bs []Bar) Bar {
	if len(bs) == 0 {
		return Bar{}
	}
	r := Bar{Known: true, State: "done"}
	sum := 0
	for _, b := range bs {
		sum += b.Pct
		if b.ETA.After(r.ETA) {
			r.ETA = b.ETA
		}
		switch {
		case outranks(b.State, r.State):
			r.State = b.State
		case b.State != "done" && r.State == "done":
			r.State = ""
		}
	}
	r.Pct = sum / len(bs)
	if r.State == "done" {
		r.ETA = time.Time{}
	}
	return r
}

// outranks reports whether an open ask in state s replaces cur on a
// roll-up: blocked always does, a question unless cur is blocked.
func outranks(s, cur string) bool {
	return s == "blocked" || s == "question" && cur != "blocked"
}

// Bars is every agent's bar, a leader's being the roll-up of its squad
// unless it reported progress or done itself for the current task; its own
// open ask shows on the roll-up.
func Bars(as []*Agent) map[string]Bar {
	out := make(map[string]Bar, len(as))
	squad := map[string][]Bar{}
	for _, a := range as {
		b := a.BarAt()
		out[a.Name] = b
		if a.LeadBy != "" {
			squad[a.LeadBy] = append(squad[a.LeadBy], b)
		}
	}
	for _, a := range as {
		ms, own := squad[a.Name], out[a.Name]
		if !a.Leader || len(ms) == 0 || own.Known {
			continue
		}
		r := Rollup(ms)
		r.Squad = true
		if outranks(own.State, r.State) {
			r.State = own.State // the leader's own open ask outranks its squad's
		}
		out[a.Name] = r
	}
	return out
}

// BarCells is the width of the bar itself.
const BarCells = 10

// Cells is the bar drawn in BarCells cells: ▓ for what is done, ░ for what
// is left.
func (b Bar) Cells() string {
	n := min(max(b.Pct, 0), 100) * BarCells / 100
	return strings.Repeat("▓", n) + strings.Repeat("░", BarCells-n)
}

// Label is what follows the cells: "40% ~13:15", "Σ" before a squad's
// roll-up, the state of an open ask, or "done".
func (b Bar) Label() string {
	if !b.Known {
		return ""
	}
	s := strconv.Itoa(b.Pct) + "%"
	if b.Squad {
		s = "Σ" + s
	}
	if b.State != "" {
		return s + " " + b.State
	}
	if !b.ETA.IsZero() {
		s += " ~" + b.ETA.Format("15:04")
	}
	return s
}

// String is the full bar, "▓▓▓▓░░░░░░ 40% ~13:15"; "" when unknown.
func (b Bar) String() string {
	if !b.Known {
		return ""
	}
	return b.Cells() + " " + b.Label()
}

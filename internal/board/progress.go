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

// progressRe matches a "progress: 40% eta 13:15" line; the eta is optional
// and may be a clock time or a duration ("eta 25m", "eta 1h").
var progressRe = regexp.MustCompile(`(?i)^\s*[-*]?\s*progress:\s*(\d{1,3})\s*%\s*(?:(?:eta|~)\s*(?:(\d{1,2}):(\d{2})|(\d+)\s*(m|min|h)))?\s*$`)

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

// OnlyProgress reports whether a summary is nothing but a progress line:
// such a report updates the bar and wakes nobody (ADR-237).
func OnlyProgress(text string) bool {
	t := strings.TrimSpace(text)
	return t != "" && !strings.Contains(t, "\n") && progressRe.MatchString(t)
}

// Bar is what the progress column draws for one agent, a leader's squad or
// a plan (ADR-237).
type Bar struct {
	Known bool      // false: nothing to draw (no report and no estimate)
	Pct   int       // 0-100
	ETA   time.Time // zero: none
	Guess bool      // from the run ledger's estimate, not the agent's word
	State string    // "done", "blocked" or "question" when that is where it stands
	Squad bool      // a leader's roll-up over its squad
}

// guessCap keeps a guessed bar below 100% until the agent reports done.
const guessCap = 95

// BarAt is the agent's bar: done is 100%; else its own latest progress line
// for the current task; else a guess from the task's elapsed time against
// the spawn estimate's p50 and p90 (ADR-208): 0-60% up to p50, 60-90% up to
// p90, then 95% with no ETA. An open blocked or question report sets State.
func (a *Agent) BarAt(now time.Time) Bar {
	r := a.Report
	start := a.taskStart()
	current := func(t time.Time) bool { return !t.Before(start) }
	if r != nil && r.State == "done" && current(r.At) {
		return Bar{Known: true, Pct: 100, State: "done"}
	}
	var b Bar
	switch p := a.Progress; {
	case p != nil && current(p.At):
		b = Bar{Known: true, Pct: p.Pct, ETA: p.ETA}
	case a.Estimate != nil && a.Status != "queued":
		b = guess(*a.Estimate, start, now)
	}
	if a.OpenAsk() {
		b.State = r.State // kept on an unknown bar too, for a leader's roll-up
	}
	return b
}

// taskStart is when the current task began: TaskAt, else creation.
func (a *Agent) taskStart() time.Time {
	if a.TaskAt.IsZero() {
		return a.Created
	}
	return a.TaskAt
}

func guess(e Estimate, start, now time.Time) Bar {
	el := now.Sub(start).Minutes()
	p50, p90 := e.P50, max(e.P90, e.P50)
	switch {
	case el < 0 || p50 <= 0:
		return Bar{Known: true, Guess: true}
	case el < p50:
		return Bar{Known: true, Guess: true, Pct: int(60 * el / p50), ETA: start.Add(minutes(p50))}
	case el < p90:
		return Bar{Known: true, Guess: true, Pct: 60 + int(30*(el-p50)/(p90-p50)), ETA: start.Add(minutes(p90))}
	}
	return Bar{Known: true, Guess: true, Pct: guessCap}
}

func minutes(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }

// Rollup is the mean of bars, each unknown one counting as a guessed 0%,
// with the latest ETA. It is done only when every bar is, and a guess when
// any part is; an open ask in any part shows (blocked before question).
func Rollup(bs []Bar) Bar {
	if len(bs) == 0 {
		return Bar{}
	}
	r := Bar{Known: true, State: "done"}
	sum := 0
	for _, b := range bs {
		sum += b.Pct
		r.Guess = r.Guess || b.Guess || !b.Known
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
func Bars(as []*Agent, now time.Time) map[string]Bar {
	out := make(map[string]Bar, len(as))
	squad := map[string][]Bar{}
	for _, a := range as {
		b := a.BarAt(now)
		out[a.Name] = b
		if a.LeadBy != "" {
			squad[a.LeadBy] = append(squad[a.LeadBy], b)
		}
	}
	for _, a := range as {
		ms, own := squad[a.Name], out[a.Name]
		if !a.Leader || len(ms) == 0 || (own.Known && !own.Guess) {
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

// Cells is the bar drawn in BarCells cells: ▓ for a self-reported part, ▒
// for a guessed one, ░ for what is left.
func (b Bar) Cells() string {
	fill := "▓"
	if b.Guess {
		fill = "▒"
	}
	n := min(max(b.Pct, 0), 100) * BarCells / 100
	return strings.Repeat(fill, n) + strings.Repeat("░", BarCells-n)
}

// Label is what follows the cells: "40% ~13:15", "≈30% ~13:15" for a guess,
// "Σ" before a squad's roll-up, the state of an open ask, or "done".
func (b Bar) Label() string {
	if !b.Known {
		return ""
	}
	s := strconv.Itoa(b.Pct) + "%"
	if b.Guess {
		s = "≈" + s
	}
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

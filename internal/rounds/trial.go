package rounds

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
)

// Metrics are the trial's measures over one window, from fleet's own
// records: asks the agents sent up, and the user's decide page opens,
// answers and minutes on them from the artifact host's access log.
type Metrics struct {
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	Asks        int       `json:"asks"`
	Opens       int       `json:"opens"`
	Answers     int       `json:"answers"`
	PageMinutes float64   `json:"page_minutes"`
}

// Days is the window's length in days, at least one.
func (m Metrics) Days() float64 { return max(m.To.Sub(m.From).Hours()/24, 1) }

// PerDay is v a day.
func (m Metrics) PerDay(v float64) float64 { return v / m.Days() }

// systemFrom are the senders fleet itself reports as.
var systemFrom = map[string]bool{"deck": true, "burst": true, "pomodoro": true, "capture": true, "rounds": true}

// systemText starts a question fleet writes on an agent's behalf: a
// recycle, a re-surface, a page answer handed on, a refused done.
var systemText = []string{"recycle", "resurface", "answer from page", "the user answered", "done, but", "scheduled run"}

// CountAsks counts the question and blocked reports agents sent the
// admiral in m's window; fleet's own notes don't count.
func (m *Metrics) CountAsks(msgs []mail.Msg) {
	for _, x := range msgs {
		if x.Kind != mail.KindReport || x.T.Before(m.From) || !x.T.Before(m.To) || systemFrom[x.From] || strings.HasPrefix(x.From, "decide-") {
			continue
		}
		state, rest, _ := strings.Cut(x.Text, ":")
		if state != "question" && state != "blocked" {
			continue
		}
		rest = strings.ToLower(strings.TrimSpace(rest))
		if !slices.ContainsFunc(systemText, func(p string) bool { return strings.HasPrefix(rest, p) }) {
			m.Asks++
		}
	}
}

// readCap is the most one page view counts: a tab left open is not reading.
const readCap = 30 * time.Minute

// CountPages reads `artifact access-log` (UTC time, who, allow|DENY,
// path) for the decide pages in m's window: opens, answers sent, and per
// answer the minutes from the first open in the readCap before it.
func (m *Metrics) CountPages(log string) {
	opens := map[string][]time.Time{}
	for l := range strings.SplitSeq(log, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 4 || f[2] != "allow" {
			continue
		}
		t, err := time.ParseInLocation(time.DateTime, f[0], time.UTC)
		if err != nil || t.Before(m.From) || !t.Before(m.To) {
			continue
		}
		if name, ok := strings.CutPrefix(f[3], "/_answer/"); ok {
			name, sent := strings.CutSuffix(name, " sent")
			if !sent || !strings.HasPrefix(name, "decide-") {
				continue
			}
			m.Answers++
			for _, o := range opens[name] {
				if d := t.Sub(o); d >= 0 && d <= readCap {
					m.PageMinutes += d.Minutes()
					break
				}
			}
			delete(opens, name)
			continue
		}
		name := strings.Trim(strings.TrimSuffix(f[3], "index.html"), "/")
		if strings.HasPrefix(name, "decide-") && !strings.Contains(name, "/") {
			m.Opens++
			opens[name] = append(opens[name], t)
		}
	}
}

// TrialPage is the trial's result page.
const TrialPage = "decide-rounds-trial"

// Keep is the trial's recommendation: keep the rounds unless the user
// spent more time on pages and opened more of them a day than before.
// PROPOSED by us.
func Keep(before, after Metrics) bool {
	return after.PerDay(after.PageMinutes) <= before.PerDay(before.PageMinutes) ||
		after.PerDay(float64(after.Opens)) <= before.PerDay(float64(before.Opens))
}

// TrialBrief compares the trial week with the week before it and asks
// whether to keep the rounds.
func TrialBrief(t Trial, after Metrics) page.Brief {
	b := t.Baseline
	kpi := func(label string, v func(Metrics) float64, unit string) page.KPI {
		x, y := b.PerDay(v(b)), after.PerDay(v(after))
		k := page.KPI{Value: fmt.Sprintf("%.1f → %.1f%s", x, y, unit), Label: label + " a day, week before → trial week", State: "ok"}
		if y > x {
			k.State = "warn"
		}
		return k
	}
	keep := Keep(b, after)
	rec, verdict := "keep", "Keep the rounds"
	if !keep {
		rec, verdict = "drop", "Drop the rounds"
	}
	return page.Brief{
		Page:  TrialPage,
		Kind:  "decision",
		Title: fmt.Sprintf("%s: %.0f min a day on decision pages, was %.0f", verdict, after.PerDay(after.PageMinutes), b.PerDay(b.PageMinutes)),
		Date:  after.To.Format(time.DateOnly),
		Summary: page.Summary{
			Answer: fmt.Sprintf("Trial week %s to %s against the week before [1]. The rounds are kept when time on pages or page opens a day went down.", after.From.Format("2 Jan"), after.To.Format("2 Jan")),
		},
		Confidence: &page.Confidence{Level: "medium", Basis: "one week each from fleet's own records [1]; other work changed the same week, so the numbers move for more than one reason"},
		KPIs: []page.KPI{
			kpi("Minutes on pages", func(m Metrics) float64 { return m.PageMinutes }, " min"),
			kpi("Page opens", func(m Metrics) float64 { return float64(m.Opens) }, ""),
			kpi("Answers sent", func(m Metrics) float64 { return float64(m.Answers) }, ""),
			kpi("Agent asks", func(m Metrics) float64 { return float64(m.Asks) }, ""),
		},
		Decisions: []page.Decision{{
			ID:       "rounds",
			Question: "Keep the decision rounds at set times?",
			Options: []page.Option{
				{ID: "keep", Label: "Keep", Consequence: "Questions that can wait keep reaching you together, twice a day."},
				{ID: "drop", Label: "Drop", Consequence: "Questions reach you as they come again; the admiral empties times under [rounds]."},
			},
			Recommend: rec,
		}},
		Sources: []page.Source{{ID: 1, Title: "fleet records", Quote: "question and blocked reports in the admiral's inbox; decide page opens and answers in the artifact host's access log"}},
	}
}

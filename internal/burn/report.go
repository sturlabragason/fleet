package burn

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/runs"
)

// A burn window is the live ticks that spawned agents, each within SpanGap
// of the one before (ADR-235). The 30-minute timer spawns on consecutive
// ticks while a reset is near, so a gap of two hours means the window closed.
const SpanGap = 2 * time.Hour

// SpanStale closes a window whose last spawn is this old even while one of
// its agents still works, so a stuck agent can't hold the report back.
const SpanStale = 6 * time.Hour

// ReadLog reads every tick in home/logs/burn.jsonl, oldest first; a line
// that does not parse is skipped.
func ReadLog(home string) ([]TickResult, error) {
	f, err := os.Open(filepath.Join(home, "logs", "burn.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("read burn log: %w", err)
	}
	defer f.Close()
	var out []TickResult
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var t TickResult
		if json.Unmarshal(sc.Bytes(), &t) == nil {
			out = append(out, t)
		}
	}
	return out, sc.Err()
}

// Spawn is one agent a live tick started, or tried to.
type Spawn struct {
	At    time.Time `json:"at"`
	Group string    `json:"group,omitempty"`
	SpawnPlan
}

// Span is one burn window: its first and last spawning tick and what they
// started.
type Span struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Spawns []Spawn   `json:"spawns"`
}

// Spans groups the live ticks that started agents into burn windows. A
// dry-run tick only plans, so it is no part of one. Only a spawn that
// started opens or extends a window: a spawn that failed is listed in the
// window it falls inside and is dropped outside one, or a profile that
// fails every tick would hold its window open for good.
func Spans(ticks []TickResult) []Span {
	var out []Span
	var failed []Spawn
	for _, t := range ticks {
		if t.DryRun {
			continue
		}
		var sp []Spawn
		started := false
		for _, pp := range t.Profiles {
			for _, s := range pp.PlannedSpawns {
				if s.Spawned || s.Error != "" {
					sp = append(sp, Spawn{At: t.At, Group: pp.Group, SpawnPlan: s})
					started = started || s.Spawned
				}
			}
		}
		switch n := len(out); {
		case !started:
			failed = append(failed, sp...)
		case n > 0 && t.At.Sub(out[n-1].End) <= SpanGap:
			out[n-1].End = t.At
			out[n-1].Spawns = append(append(out[n-1].Spawns, failed...), sp...)
			failed = nil
		default:
			out = append(out, Span{Start: t.At, End: t.At, Spawns: sp})
			failed = nil
		}
	}
	return out
}

// Outcome is what became of one spawn, gathered when its window closes.
type Outcome struct {
	Spawn
	State    string      // its last report's state, else its board status
	Report   string      // its last report's text during this run
	Working  bool        // still working on the board
	Finished time.Time   // its first done, else its close; zero while it runs
	Branch   string      // fleet/<agent>
	Gone     bool        // the branch no longer exists
	Ahead    int         // commits on the branch beyond main
	Merged   bool        // fleet merged its work into main (a merge event, or every commit is in main)
	PR       string      // a pull request from the branch
	Result   string      // its result file, when written during this run
	Spend    *runs.Spend // from the run ledger, once it closed
	Retried  time.Time   // a later tick spawned the same task again
}

// Waiting is why the user has to look at o, "" when nothing waits on them.
func (o Outcome) Waiting() string {
	switch {
	case !o.Retried.IsZero():
		return ""
	case o.Error != "":
		return "spawn failed: " + o.Error
	case o.State == "blocked" || o.State == "question":
		return o.State + ": " + headline(o.Report)
	case o.Ahead > 0 && !o.Merged:
		return fmt.Sprintf("%d commit(s) on %s, not merged", o.Ahead, o.Branch)
	}
	return ""
}

// QuotaUse is one profile's quota left at its first spawn in a window and
// when the window's last agent finished.
type QuotaUse struct {
	Profile string
	Group   string
	Start   float64
	End     float64
	HasEnd  bool
	Reset   bool // the quota reset in between, so End is not Start minus use
}

// QuotaUses reads, from the tick log, every spawning profile's quota at its
// first spawn in s and at the first tick at or after closeAt, when its
// agents had finished (else the last tick before it).
func QuotaUses(ticks []TickResult, s Span, closeAt time.Time) []QuotaUse {
	type key struct{ p, g string }
	first := map[key]time.Time{}
	var keys []key
	for _, sp := range s.Spawns {
		k := key{sp.Profile, sp.Group}
		if _, ok := first[k]; !ok {
			first[k] = sp.At
			keys = append(keys, k)
		}
	}
	out := make([]QuotaUse, 0, len(keys))
	for _, k := range keys {
		u := QuotaUse{Profile: k.p, Group: k.g}
		var startReset time.Time
		for _, t := range ticks {
			if t.At.Before(first[k]) {
				continue
			}
			w := t.window(k.p, k.g)
			if w == nil {
				continue
			}
			if t.At.Equal(first[k]) {
				u.Start, startReset = w.RemainingPct, w.ResetAt
				continue
			}
			u.End, u.HasEnd = w.RemainingPct, true
			// Readers report the same reset a few milliseconds apart.
			u.Reset = !startReset.IsZero() && !w.ResetAt.IsZero() && w.ResetAt.Sub(startReset).Abs() > time.Hour
			if !t.At.Before(closeAt) {
				break
			}
		}
		out = append(out, u)
	}
	return out
}

// window is profile/group's quota window in this tick, nil when unread.
func (t TickResult) window(profile, group string) *Window {
	for _, pp := range t.Profiles {
		if pp.Profile == profile && pp.Group == group {
			return pp.Window
		}
	}
	return nil
}

// Report is one published burn report: the window it covers, what became
// of every spawn in it and the quota they used.
type Report struct {
	Span     Span
	Outcomes []Outcome
	Quota    []QuotaUse
	Now      time.Time
}

// PageName is the artifact the report publishes as: one per window, named
// after its first spawn, so a later window never replaces an earlier page.
func (r Report) PageName() string {
	return "burn-report-" + r.Span.Start.Format("20060102-1504")
}

// Period is the time the report covers, such as "30 Nov 00:00-01:01".
func (r Report) Period() string {
	a, b := r.Span.Start, r.Span.End
	switch {
	case a.Equal(b):
		return a.Format("2 Jan 15:04")
	case a.YearDay() == b.YearDay() && a.Year() == b.Year():
		return a.Format("2 Jan 15:04") + "-" + b.Format("15:04")
	}
	return a.Format("2 Jan 15:04") + " - " + b.Format("2 Jan 15:04")
}

// Tally is a window's headline figures: agents that started, merged,
// wait on the user and still work, and spawns that failed to start.
type Tally struct {
	Ran     int `json:"ran"`
	Merged  int `json:"merged"`
	Waiting int `json:"waiting"`
	Working int `json:"working"`
	Failed  int `json:"failed"`
}

// Counts tallies the outcomes; a spawn that failed counts as failed, not run.
func (r Report) Counts() Tally {
	var t Tally
	for _, o := range r.Outcomes {
		if o.Error != "" {
			t.Failed++
		} else {
			t.Ran++
		}
		if o.Merged {
			t.Merged++
		}
		if o.Waiting() != "" {
			t.Waiting++
		}
		if o.Working {
			t.Working++
		}
	}
	return t
}

// Brief is the report as an ADR-197 status page.
func (r Report) Brief() page.Brief {
	c := r.Counts()
	ran, merged, waiting, working := c.Ran, c.Merged, c.Waiting, c.Working
	var profiles []string
	for _, q := range r.Quota {
		if n := profileLabel(q.Profile, q.Group); !slices.Contains(profiles, n) {
			profiles = append(profiles, n)
		}
	}
	tokens, aic := 0.0, 0.0
	for _, o := range r.Outcomes {
		if o.Spend != nil {
			tokens += float64(o.Spend.Tokens)
			aic += o.Spend.AIC
		}
	}
	answer := fmt.Sprintf("%d burn agent(s) ran on %s. %d merged, %d wait on you", ran, strings.Join(profiles, ", "), merged, waiting)
	if c.Failed > 0 {
		answer += fmt.Sprintf(", %d failed to start", c.Failed)
	}
	if working > 0 {
		answer += fmt.Sprintf(", %d still working", working)
	}
	b := page.Brief{
		Page:   r.PageName(),
		Kind:   "status",
		Title:  fmt.Sprintf("Burn %s: %d agent(s), %d merged, %d wait on you", r.Period(), ran, merged, waiting),
		Date:   r.Now.Format("2006-01-02 15:04"),
		Author: "fleet burn",
		Summary: page.Summary{
			Answer: words(answer+".", 45),
		},
		KPIs: []page.KPI{
			{Value: fmt.Sprint(ran), Label: "agents run"},
			{Value: fmt.Sprint(merged), Label: "merged", State: "ok"},
			{Value: fmt.Sprint(waiting), Label: "wait on you", State: map[bool]string{true: "warn", false: "ok"}[waiting > 0]},
			{Value: spendText(tokens, aic), Label: "spend of closed runs"},
		},
	}
	b.Summary.Points = append(b.Summary.Points, words(fmt.Sprintf("%s: %d agent(s) on %s.", r.Period(), len(r.Span.Spawns), strings.Join(spanProfiles(r.Span), ", ")), 30))
	if waiting > 0 {
		b.Summary.Ask = "Look at the rows under Status: each says what it needs from you."
	}

	ran2 := &page.Table{Columns: []string{"Started", "Agent", "Profile", "Task", "Result", "Branch", "Spend"}}
	for _, o := range r.Outcomes {
		res := o.State
		if h := headline(o.Report); h != "" {
			res += ": " + words(h, 25)
		}
		if o.Working {
			res = "still working"
		}
		if !o.Retried.IsZero() {
			res = "ran again " + o.Retried.Format("2 Jan 15:04") + " · " + res
		}
		sp := "-"
		if o.Spend != nil {
			sp = spendText(float64(o.Spend.Tokens), o.Spend.AIC)
		}
		ran2.Rows = append(ran2.Rows, []string{o.At.Format("2 Jan 15:04"), o.Agent, profileLabel(o.Profile, o.Group) + modelNote(o.Model),
			noCites(words(o.Task.Description, 20)), noCites(res), branchText(o), sp})
	}
	b.Sections = append(b.Sections, page.Section{
		Heading: "What ran",
		Text:    "Each agent burn started in this window, from the `+burn` task list, and what became of it. Burn agents never merge themselves: a branch with commits waits for your review.",
		Table:   ran2,
	})
	qt := &page.Table{Columns: []string{"Profile", "Left at first spawn", "Left when done", "Note"}}
	for _, q := range r.Quota {
		end, note := "-", ""
		if q.HasEnd {
			end = fmt.Sprintf("%.1f%%", q.End)
		}
		if q.Reset {
			note = "quota reset in between"
		}
		qt.Rows = append(qt.Rows, []string{profileLabel(q.Profile, q.Group), fmt.Sprintf("%.1f%%", q.Start), end, note})
	}
	b.Sections = append(b.Sections, page.Section{
		Heading: "Quota used",
		Text:    "Quota left on each profile at its first spawn and at the first burn tick after its agents finished. The quota readers report what is left, not cost; the spend per run is in the table above.",
		Table:   qt,
	})

	for _, o := range r.Outcomes {
		w := o.Waiting()
		if w == "" {
			continue
		}
		state, next := "warn", "Review the branch, then merge it with `fleet merge` or delete it."
		switch {
		case o.Error != "":
			state, next = "bad", "Check the profile and the task's dir; the task stays pending for the next window."
		case o.State == "blocked" || o.State == "question":
			next = "Read its report below and answer it, or close the task."
		}
		b.Status = append(b.Status, page.StatusRow{Item: o.Agent, State: state, Note: noCites(words(w, 30)), Next: next})
	}
	if len(b.Status) == 0 {
		b.Status = []page.StatusRow{{Item: "Nothing waits on you", State: "ok"}}
	}

	for _, o := range r.Outcomes {
		var t strings.Builder
		fmt.Fprintf(&t, "Task: %s", o.Task.Description)
		if o.Report != "" {
			fmt.Fprintf(&t, "\n\nLast report:\n%s", clip(o.Report, 3000))
		}
		if o.Result != "" {
			fmt.Fprintf(&t, "\n\nResult file:\n%s", clip(o.Result, 3000))
		}
		b.Details = append(b.Details, page.Detail{Heading: o.Agent + " (" + profileLabel(o.Profile, o.Group) + ")", Text: noCites(t.String())})
	}
	return b
}

func profileLabel(p, g string) string {
	if g == "" {
		return p
	}
	return p + "/" + g
}

func modelNote(m string) string {
	if m == "" {
		return ""
	}
	return " (" + m + ")"
}

func spanProfiles(s Span) []string {
	var out []string
	for _, sp := range s.Spawns {
		if n := profileLabel(sp.Profile, sp.Group); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func branchText(o Outcome) string {
	var t string
	switch {
	case o.Error != "":
		return "-"
	case o.Merged:
		t = "merged"
	case o.Ahead > 0:
		t = fmt.Sprintf("%d commit(s), not merged", o.Ahead)
	case o.Gone:
		t = "branch deleted"
	default:
		t = "no commits"
	}
	t = "`" + o.Branch + "` " + t
	if o.PR != "" {
		t += " · PR " + o.PR
	}
	return t
}

func spendText(tokens, aic float64) string {
	var parts []string
	if tokens > 0 {
		parts = append(parts, fmt.Sprintf("%.1fM tokens", tokens/1e6))
	}
	if aic > 0 {
		parts = append(parts, fmt.Sprintf("%.0f AI credits", aic))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " + ")
}

// headline is the first line of a report without its state prefix.
func headline(report string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(report), "\n")
	if st, rest, ok := strings.Cut(l, ":"); ok && !strings.ContainsAny(st, " \t") {
		l = rest
	}
	return strings.TrimSpace(l)
}

// words keeps the first n words of s, which is what the page format allows.
func words(s string, n int) string {
	f := strings.Fields(s)
	if len(f) <= n {
		return strings.Join(f, " ")
	}
	return strings.Join(f[:n], " ") + "…"
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "\n…"
}

var citeLike = regexp.MustCompile(`\[(\d+)\]`)

// noCites keeps an agent's "[2]" from reading as a citation the page lacks.
func noCites(s string) string { return citeLike.ReplaceAllString(s, "($1)") }

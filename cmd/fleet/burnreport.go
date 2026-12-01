package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/runs"
	"github.com/sturlabragason/fleet/internal/update"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// burnReportFile remembers the end of the last burn window a report
// covered, so each window is published once (ADR-235).
const burnReportFile = "burn-report.json"

type burnReportState struct {
	Through time.Time `json:"through"`
}

func readBurnReportState(home string) (burnReportState, bool) {
	var st burnReportState
	b, err := os.ReadFile(filepath.Join(home, burnReportFile))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return st, false
	}
	return st, true
}

func writeBurnReportState(home string, st burnReportState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(home, burnReportFile), append(b, '\n'), 0o600)
}

// burnReportOpts says which windows a report covers and where it goes.
type burnReportOpts struct {
	since   time.Time // windows that end after this; zero: after the last report
	auto    bool      // from --tick: only once the newest window has closed
	outPath string    // write the page here instead of publishing ("-": stdout)
}

// runBurnReport publishes one page per burn window since the last report
// and tells the admiral each link. From a tick it waits until the newest
// window has closed: more than SpanGap since its last spawn and none of its
// agents still works (or the window is SpanStale old).
func runBurnReport(ctx context.Context, f *fleet.Fleet, o burnReportOpts, agents []*board.Agent, history []runs.Record, now time.Time, stdout io.Writer) error {
	ticks, err := burn.ReadLog(f.Home)
	if err != nil {
		return err
	}
	since := o.since
	st, hasState := readBurnReportState(f.Home)
	if since.IsZero() {
		since = st.Through
		if !hasState {
			// First report on this machine: the last day, not every window ever.
			since = now.Add(-24 * time.Hour)
		}
	}
	var spans []burn.Span
	for _, s := range burn.Spans(ticks) {
		if s.End.After(since) {
			spans = append(spans, s)
		}
	}
	if len(spans) == 0 {
		if !o.auto {
			fmt.Fprintf(stdout, "fleet burn: no burn window since %s\n", since.Format("2006-01-02 15:04"))
		}
		return nil
	}
	events, _ := f.Store.ReadEvents(spans[0].Start)
	g := newOutcomeGatherer(ctx, f, ticks, agents, history, events)
	for i, s := range spans {
		rep := g.report(ticks, s, now)
		if o.auto && i == len(spans)-1 && !windowClosed(rep, s, now) {
			return nil // a later tick reports it
		}
		if err := publishBurnReport(ctx, f, rep, o.outPath, len(spans) > 1, stdout); err != nil {
			return err
		}
	}
	return nil
}

// report gathers one window's outcomes and the quota its profiles used.
func (g *outcomeGatherer) report(ticks []burn.TickResult, s burn.Span, now time.Time) burn.Report {
	rep := burn.Report{Span: s, Now: now}
	closeAt := s.End
	for _, sp := range s.Spawns {
		out := g.outcome(sp)
		rep.Outcomes = append(rep.Outcomes, out)
		switch {
		case out.Working || out.Finished.IsZero():
			closeAt = now
		case out.Finished.After(closeAt):
			closeAt = out.Finished
		}
	}
	if closeAt.After(now) {
		closeAt = now
	}
	rep.Quota = burn.QuotaUses(ticks, s, closeAt)
	return rep
}

// windowClosed: no spawn within SpanGap can extend s and republish it, and
// none of its agents still works unless s is SpanStale old.
func windowClosed(rep burn.Report, s burn.Span, now time.Time) bool {
	if now.Sub(s.End) <= burn.SpanGap {
		return false
	}
	for _, out := range rep.Outcomes {
		if out.Working && now.Sub(s.End) < burn.SpanStale {
			return false
		}
	}
	return true
}

// publishBurnReport publishes one window's page (or writes it to outPath,
// with the page name added when several windows share the flag), records
// the window as reported and tells the admiral the link.
func publishBurnReport(ctx context.Context, f *fleet.Fleet, rep burn.Report, outPath string, several bool, stdout io.Writer) error {
	b := rep.Brief()
	if p := page.Check(b); len(p) > 0 {
		return fmt.Errorf("burn report does not meet the page format (ADR-197):\n  %s", strings.Join(p, "\n  "))
	}
	if outPath != "" {
		if several && outPath != "-" {
			outPath = strings.TrimSuffix(outPath, ".html") + "-" + b.Page + ".html"
		}
		return writeBurnReportHTML(b, outPath, stdout)
	}
	out, err := publishPage(ctx, b, true)
	if err != nil {
		return err
	}
	url := urlRe.FindString(out)
	if url == "" {
		url = "artifact " + b.Page
	}
	if err := writeBurnReportState(f.Home, burnReportState{Through: rep.Span.End}); err != nil {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: save report state: %v\n", err)
	}
	ran, merged, waiting, working := rep.Counts()
	note := fmt.Sprintf("burn report for %s published: %s (%d agent(s), %d merged, %d wait on the user, %d still working). Give the user the link.",
		rep.Period(), url, ran, merged, waiting, working)
	f.TellAdmiral(note)
	fmt.Fprintln(stdout, note)
	return nil
}

func writeBurnReportHTML(b page.Brief, outPath string, stdout io.Writer) error {
	html, err := page.Render(b, "")
	if err != nil {
		return err
	}
	if outPath == "-" {
		_, err = stdout.Write(html)
		return err
	}
	if err := os.WriteFile(outPath, html, 0o600); err != nil {
		return fmt.Errorf("write burn report: %w", err)
	}
	fmt.Fprintf(stdout, "wrote burn report: %s\n", outPath)
	return nil
}

// urlRe finds the first link the artifact CLI printed.
var urlRe = regexp.MustCompile(`https?://\S+`)

// outcomeGatherer finds what became of each spawn: the board, the run
// ledger, the admiral's mailbox, fleet's merge events, git and gh.
type outcomeGatherer struct {
	ctx     context.Context
	f       *fleet.Fleet
	board   map[string]*board.Agent
	history []runs.Record
	merges  map[string][]time.Time
	spawns  map[string][]time.Time // every spawn of a name: burn reuses names per task
	prs     map[string]map[string]string
}

func newOutcomeGatherer(ctx context.Context, f *fleet.Fleet, ticks []burn.TickResult, agents []*board.Agent, history []runs.Record, events []board.Event) *outcomeGatherer {
	g := &outcomeGatherer{ctx: ctx, f: f, board: map[string]*board.Agent{}, history: history,
		merges: map[string][]time.Time{}, spawns: map[string][]time.Time{}, prs: map[string]map[string]string{}}
	for _, a := range agents {
		g.board[a.Name] = a
	}
	for _, e := range events {
		if e.Kind == "merge" {
			g.merges[e.Agent] = append(g.merges[e.Agent], e.Time)
		}
	}
	for _, s := range burn.Spans(ticks) {
		for _, sp := range s.Spawns {
			g.spawns[sp.Agent] = append(g.spawns[sp.Agent], sp.At)
		}
	}
	return g
}

// next is when the agent's name (its task) was spawned again after at;
// zero when it was not.
func (g *outcomeGatherer) next(name string, at time.Time) time.Time {
	for _, t := range g.spawns[name] {
		if t.After(at) {
			return t
		}
	}
	return time.Time{}
}

func (g *outcomeGatherer) outcome(sp burn.Spawn) burn.Outcome {
	o := burn.Outcome{Spawn: sp, Branch: "fleet/" + sp.Agent, State: "no report"}
	if sp.Error != "" {
		o.State = "not started"
		return o
	}
	o.Retried = g.next(sp.Agent, sp.At)
	from, until := sp.At.Add(-time.Minute), o.Retried
	in := func(t time.Time) bool { return !t.Before(from) && (until.IsZero() || t.Before(until)) }

	if a := g.board[sp.Agent]; a != nil && in(a.Created) {
		o.State = a.Status
		o.Working = a.Status == "working" || a.Status == "starting"
	}
	for _, r := range g.history {
		if r.Name == sp.Agent && in(r.Created) {
			o.Spend = r.Spend
			o.Finished = r.Closed
			if !r.FirstDone.IsZero() {
				o.Finished = r.FirstDone
			}
			o.Merged = !r.Merged.IsZero()
		}
	}
	if ms, err := g.f.Mail().InboxFrom(mail.Admiral, sp.Agent, true, 50); err == nil {
		for _, m := range ms {
			if in(m.T) && m.Kind == mail.KindReport {
				o.Report = m.Text
				if st, _, ok := strings.Cut(m.Text, ":"); ok && mail.ValidState(st) {
					o.State = st
				}
			}
		}
	}
	for _, t := range g.merges[sp.Agent] {
		o.Merged = o.Merged || in(t)
	}

	main, err := worktree.Main(sp.Dir)
	if err != nil {
		return o
	}
	o.Ahead, o.Gone = burn.BranchAhead(g.ctx, main, o.Branch, worktree.Bases(main))
	o.Merged = o.Merged || o.Ahead > 0 && worktree.Merged(main, o.Branch)
	o.PR = g.pr(main, o.Branch)
	res := filepath.Join(worktree.Path(main, sp.Agent), fleet.DefaultResult)
	if fi, err := os.Stat(res); err == nil && in(fi.ModTime()) {
		if b, err := os.ReadFile(res); err == nil {
			o.Result = string(b)
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: %v\n", err)
	}
	return o
}

// pr is the URL of a pull request from branch in repo main, "" when there
// is none or gh is missing; one gh call per repo.
func (g *outcomeGatherer) pr(main, branch string) string {
	byBranch, ok := g.prs[main]
	if !ok {
		byBranch = map[string]string{}
		g.prs[main] = byBranch
		t, err := companion.Find(update.GH)
		if err != nil {
			return ""
		}
		out, err := t.Run(g.ctx, companion.Opts{Dir: main, Timeout: 30 * time.Second}, "pr", "list", "--state", "all", "--limit", "200", "--json", "url,headRefName")
		if err != nil {
			fmt.Fprintf(os.Stderr, "fleet burn: warning: gh pr list in %s: %v\n", main, err)
			return ""
		}
		var prs []struct {
			URL  string `json:"url"`
			Head string `json:"headRefName"`
		}
		if json.Unmarshal(out, &prs) == nil {
			for _, p := range prs {
				if _, seen := byBranch[p.Head]; !seen {
					byBranch[p.Head] = p.URL
				}
			}
		}
	}
	return byBranch[branch]
}

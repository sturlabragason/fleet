package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/rounds"
	"github.com/sturlabragason/fleet/internal/runs"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

// roundRun is one job's run: what it may read and the state it changes.
type roundRun struct {
	ctx context.Context
	f   *fleet.Fleet
	c   rounds.Config
	st  *rounds.State
	job rounds.Job
	dry bool
}

// roundsJobs are the jobs a tick runs (ADR-291).
var roundsJobs = map[string]func(r roundRun) error{
	rounds.JobTrialStart: roundTrialStart,
	rounds.JobSweep:      roundSweep,
	rounds.JobTrial:      roundTrial,
	rounds.JobRound:      roundRound,
	rounds.JobWeekly:     roundWeekly,
}

// roundsFrom is the sender of the rounds' reports to the admiral.
const roundsFrom = "rounds"

func (r roundRun) report(text string) {
	fmt.Println(text)
	if r.dry || !supervisor.Exists(r.f.Home, board.Main) {
		return
	}
	if err := r.f.ReportToAdmiral(mail.BoxOf(board.Main), roundsFrom, "progress", text); err != nil {
		logx.For("rounds").Warn("report", "err", err)
	}
}

// publish checks and publishes b and returns its URL; dry only checks.
func (r roundRun) publish(b page.Brief) (string, error) {
	if p := page.Check(b); len(p) > 0 {
		return "", fmt.Errorf("%s does not meet the page format: %s", b.Page, strings.Join(p, "; "))
	}
	if r.dry {
		return "(dry run) " + b.Page, nil
	}
	out, err := publishPage(r.ctx, b, true)
	return firstURL(out), err
}

// measure is the trial's metrics from fleet's own records.
func measure(ctx context.Context, f *fleet.Fleet, from, to time.Time) (rounds.Metrics, error) {
	m := rounds.Metrics{From: from, To: to}
	msgs, err := f.Mail().Inbox(mail.BoxOf(board.Main), true, 1<<20)
	if err != nil {
		return m, fmt.Errorf("admiral reports: %w", err)
	}
	m.CountAsks(msgs)
	log, err := pages.AccessLog(ctx, fmt.Sprintf("%dd", int(time.Since(from).Hours()/24)+2))
	if err != nil {
		return m, err
	}
	m.CountPages(log)
	return m, nil
}

func roundTrialStart(r roundRun) error {
	now := r.job.Slot
	m, err := measure(r.ctx, r.f, now.AddDate(0, 0, -7), now)
	if err != nil {
		return err
	}
	if !r.dry {
		r.st.Trial = &rounds.Trial{Start: now, Until: r.c.TrialUntil, Baseline: m}
	}
	fmt.Printf("trial baseline, last 7 days: %d asks, %d page opens, %d answers, %.0f min on pages\n", m.Asks, m.Opens, m.Answers, m.PageMinutes)
	return nil
}

func roundTrial(r roundRun) error {
	t := r.st.Trial
	if t == nil {
		return errors.New("no baseline: the trial has not started")
	}
	m, err := measure(r.ctx, r.f, t.Start, r.job.Slot)
	if err != nil {
		return err
	}
	b := rounds.TrialBrief(*t, m)
	url, err := r.publish(b)
	if err != nil {
		return err
	}
	if !r.dry {
		t.Result, t.Page = &m, b.Page
	}
	r.report("rounds trial compared, keep or drop on the page and in today's round: " + url)
	return nil
}

func roundRound(r roundRun) error {
	if r.dry {
		cards, err := deckLoad(r.f)
		fmt.Printf("(dry run) a round now would show %d cards\n", min(len(cards), deck.MaxPageCards))
		return err
	}
	out, n, err := publishDeck(r.ctx, r.f)
	if err != nil {
		return err
	}
	if n == 0 {
		logx.For("rounds").Info("round: no open questions, no page")
		return nil
	}
	url := firstURL(out)
	notify(r.ctx, "fleet: decision round", fmt.Sprintf("%d questions on one page", n))
	r.report(fmt.Sprintf("decision round: %d open questions on one page: %s", n, url))
	return nil
}

func roundWeekly(r roundRun) error {
	to := r.job.Slot
	from := to.AddDate(0, 0, -7)
	calls, err := rounds.LogCalls(r.f.Home, from, to, firstName(), agentCtx(r.f, from.AddDate(0, 0, -14)))
	bc, berr := rounds.BriefCalls(r.f.Home, from, to)
	if err := errors.Join(err, berr); err != nil {
		return err
	}
	calls = append(calls, bc...)
	if len(calls) == 0 {
		logx.For("rounds").Info("weekly: no calls last week")
		return nil
	}
	ctxs, by := rounds.ByCtx(calls)
	var lines []string
	for _, c := range ctxs {
		url, err := r.publish(rounds.CallsBrief(c, by[c], from, to))
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s (%d): %s", c, len(by[c]), url))
	}
	if !r.dry {
		notify(r.ctx, "fleet: last week's calls", fmt.Sprintf("%d calls in %d contexts", len(calls), len(ctxs)))
	}
	r.report(fmt.Sprintf("Monday list: %d calls agents made on their own last week, each with its undo; one page per context:\n%s", len(calls), strings.Join(lines, "\n")))
	return nil
}

// firstName is the user's first name from the passwd entry, so the list
// leaves out decisions that name the user as the one who made them.
func firstName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	n, _, _ := strings.Cut(strings.TrimSpace(u.Name), " ")
	return n
}

// agentCtx maps an agent name to the user's context: its dir on the board
// or in a closed record, through the todo store when one is registered,
// else its repo's name; an agent gone from both is placed by its repo in
// the run ledger since since. Not an agent: "". PROPOSED by us.
func agentCtx(f *fleet.Fleet, since time.Time) func(string) string {
	b := f.Store.Load()
	dirs := map[string]string{}
	for n, a := range b.Agents {
		dirs[n] = fleet.WorkDir(a)
	}
	for _, c := range b.ClosedRecords() {
		if _, ok := dirs[c.Agent.Name]; !ok {
			dirs[c.Agent.Name] = fleet.WorkDir(&c.Agent)
		}
	}
	recs, err := runs.Read(f.Home, since)
	if err != nil {
		logx.For("rounds").Warn("run ledger; agents gone from the board stay general", "err", err)
	}
	for _, r := range recs {
		if _, ok := dirs[r.Name]; !ok {
			dirs[r.Name] = cmp.Or(r.RepoDir, r.Repo)
		}
	}
	ctxOf := map[string]string{} // dir: context, with no todo store its base name
	_, _ = fleet.TodoDo(func(_ context.Context, s todo.Store) error {
		for _, d := range dirs {
			if filepath.IsAbs(d) {
				ctxOf[d] = s.Context(d)
			}
		}
		return nil
	})
	byRepo := map[string]string{}
	for _, d := range dirs {
		if filepath.IsAbs(d) {
			ctxOf[d] = cmp.Or(ctxOf[d], filepath.Base(d))
			byRepo[filepath.Base(d)] = ctxOf[d]
		}
	}
	return func(name string) string {
		d := dirs[name]
		if d == "" || filepath.IsAbs(d) {
			return ctxOf[d]
		}
		return cmp.Or(byRepo[d], d) // an older ledger line: the repo's name only
	}
}

// roundSweep deletes decide pages nobody answered in page_days (ADR-291):
// a copy goes to deck/expired first; a page on the deck keeps its cards
// there, so its question comes back in the next round; one that is not is
// named to the admiral to ask again if still open.
func roundSweep(r roundRun) error {
	days := cmp.Or(r.c.PageDays, 7)
	list, err := pages.List(r.ctx)
	if err != nil {
		return err
	}
	var gone, unsaved []string
	var errs []error
	for _, l := range rounds.Old(list, r.job.Slot.AddDate(0, 0, -days), deck.PageName) {
		answered, err := pages.AnsweredSince(r.ctx, l.Name, l.Updated)
		if err != nil || answered {
			errs = append(errs, err)
			continue
		}
		if r.dry {
			fmt.Printf("(dry run) would delete %s, unanswered since %s\n", l.Name, l.Updated.Local().Format(time.DateOnly))
			continue
		}
		onDeck, err := expirePage(r.ctx, r.f.Home, l.Name, r.job.Slot)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		gone = append(gone, l.Name)
		if !onDeck {
			unsaved = append(unsaved, l.Name)
		}
	}
	if len(gone) > 0 {
		msg := fmt.Sprintf("deleted %d decision pages nobody answered in %d days; a copy of each is in %s. Their cards stay on the deck for the next round.", len(gone), days, expiredDir(r.f.Home))
		if len(unsaved) > 0 {
			msg += " Not on the deck, ask again if still open: " + strings.Join(unsaved, ", ")
		}
		r.report(msg)
	}
	return errors.Join(errs...)
}

func expiredDir(home string) string { return filepath.Join(home, "deck", "expired") }

// expirePage keeps a copy of name, marks its saved cards expired (before
// the delete, so the deck never drops them as gone) and deletes it. onDeck
// is whether its cards stay on the deck.
func expirePage(ctx context.Context, home, name string, now time.Time) (onDeck bool, err error) {
	html, err := pages.PageHTML(ctx, name, false)
	if err != nil {
		return false, fmt.Errorf("copy %s before deleting: %w", name, err)
	}
	if err := os.MkdirAll(expiredDir(home), 0o700); err != nil {
		return false, fmt.Errorf("expired pages dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(expiredDir(home), name+".html"), html, 0o600); err != nil {
		return false, fmt.Errorf("copy %s: %w", name, err)
	}
	s, p, ok := deck.FindPage(home, name)
	if ok && deck.OnDeck(home, p) {
		live := s
		s.Expired = now
		if err := deck.SavePage(home, s); err != nil {
			return false, err
		}
		if err := pages.Delete(ctx, name); err != nil {
			// The page is still up: unmark it so an answer there still counts.
			return false, errors.Join(err, deck.SavePage(home, live))
		}
		return true, nil
	}
	return false, pages.Delete(ctx, name)
}

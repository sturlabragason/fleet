package fleet

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// A page answer is the user's time already spent, so it is never dropped
// (ADR-268): it stays open in <home>/answers.json until the agent it went
// to reports done or the admiral closes it with fleet_note done=page:<page>.

// answerAgain is how long an open answer may wait before the admiral is
// told (again); each tell doubles it, up to answerAgainMax.
var answerAgain = 15 * time.Minute

const (
	answerAgainMax = 4 * time.Hour
	// answerRoutes bounds the agents one answer goes to, so a page whose
	// agents keep closing ends with the admiral instead of a spawn loop.
	answerRoutes = 3
)

// takeAnswers files each new answer as open and hands it to its page's
// agent, then follows every open answer up (followAnswers). A dismissed
// answer is closed instead (dismissAnswer).
func (f *Fleet) takeAnswers(ctx context.Context, as []pages.Answer, now time.Time) {
	for _, a := range as {
		if why, ok := a.Dismissed(); ok {
			f.dismissAnswer(ctx, a, why, now)
			continue
		}
		o := f.routeAnswer(ctx, pages.Open{Answer: a}, f.pageAuthorOf(a.Page), now)
		f.saveAnswer(o)
	}
	f.followAnswers(ctx, now)
}

// pageTake is pages.Take; tests replace it.
var pageTake = pages.Take

// dismissAnswer handles Close without action (ADR-278): it takes the answer
// off the page, so the page shows it was received and no one acts on it,
// closes the page's open answer and deck card, and tells no one.
func (f *Fleet) dismissAnswer(ctx context.Context, a pages.Answer, why string, now time.Time) {
	log := logx.For("pages")
	if _, _, err := pageTake(ctx, a.Page); err != nil {
		log.Warn("dismissed answer left on the page", "page", a.Page, "err", err)
	}
	if _, _, err := pages.CloseOpen(f.Home, a.Page); err != nil {
		log.Warn("open answer of a dismissed page not closed", "page", a.Page, "err", err)
	}
	if _, err := deck.DropPage(f.Home, a.Page, now); err != nil {
		log.Warn("dismissed page left on the deck", "page", a.Page, "err", err)
	}
	log.Info("page closed without action", "page", a.Page, "why", why)
}

// routeAnswer hands o to agent who: on the board it gets the answer as its
// next prompt; closed within board.ClosedKeep it is resumed with it; closed
// longer ago a fresh agent starts in its dir with its profile, route and
// permissions. With no agent, or once answerRoutes is spent, it goes to the
// admiral as a question and wakes it.
func (f *Fleet) routeAnswer(ctx context.Context, o pages.Open, who string, now time.Time) pages.Open {
	o.RoutedAt = now
	if who != "" && o.Routes < answerRoutes {
		o.Routes++
		to, how, err := f.answerTo(ctx, who, o)
		if err == nil {
			o.To, o.How = to, how
			logx.For("pages").Info("answer handed to an agent", "page", o.Page, "agent", to, "how", how)
			return o
		}
		logx.For("pages").Warn("answer not handed to its agent", "page", o.Page, "agent", who, "err", err)
	}
	o.To, o.How = "", "admiral"
	return f.tellAnswer(o, now)
}

// answerTo delivers o to who, resuming or replacing it when it closed.
func (f *Fleet) answerTo(_ context.Context, who string, o pages.Open) (to, how string, err error) {
	b := f.Store.Load()
	if _, ok := b.Agents[who]; ok {
		_, err := f.Deliver(who, AnswerPrompt(o, ""), false, true)
		return who, "author", err
	}
	if _, ok := b.ClosedRecord(who, time.Now()); ok {
		if _, _, err := f.Resume(who, AnswerPrompt(o, "")); err == nil {
			return who, "resumed", nil
		}
	}
	rec, brief, err := f.answerSpawnFrom(b, who, o.Page)
	if err != nil {
		return "", "", err
	}
	card := &board.Card{Goal: "Act on the answer from page " + o.Page, Check: NoCheck}
	if rec.Card != nil {
		card.May, card.Route = rec.Card.May, rec.Card.Route
	}
	name := f.answerName(o.Page)
	_, err = f.SpawnWith(SpawnOpts{Card: card}, name, rec.Profile, rec.Dir, AnswerPrompt(o, brief))
	return name, "spawned", err
}

// tellAnswer reports o to the admiral as a question and wakes it.
func (f *Fleet) tellAnswer(o pages.Open, now time.Time) pages.Open {
	text := PageAnswerText(o, now)
	m, err := f.Mail().ReportTo(o.Page, mail.Admiral, "question", text)
	if err != nil {
		logx.For("pages").Error("answer not reported", "page", o.Page, "err", err)
		return o
	}
	o.Told, o.Tells = now, o.Tells+1
	f.wakeBox(mail.Admiral, m.ID, o.Page, "question", ReportLine(o.Page, "question", text))
	return o
}

// followAnswers closes the open answers whose agent reported done after
// it got them and the admiral's ones taken off their page, hands one whose agent closed without that to a new one, and
// tells the admiral again about one nobody finished in time.
func (f *Fleet) followAnswers(ctx context.Context, now time.Time) {
	open, err := pages.OpenAnswers(f.Home)
	if err != nil {
		logx.For("pages").Warn("open answers unreadable", "err", err)
		return
	}
	b := f.Store.Load()
	for _, o := range open {
		ag, on := b.Agents[o.To]
		var r *board.Report
		if on {
			r = ag.Report
		} else if c, ok := b.AnyClosed(o.To); ok && o.To != "" {
			r = c.Agent.Report
		}
		switch {
		case r != nil && r.State == "done" && r.At.After(o.RoutedAt):
			f.closeAnswer(o, o.To+" reported done: "+firstLine(r.Summary))
			continue
		case o.How == "admiral" && f.answerTakenOff(ctx, o.Page):
			f.closeAnswer(o, "taken off the page")
			continue
		case o.To != "" && !on:
			o = f.routeAnswer(ctx, o, o.To, now)
		case now.Sub(lastTouch(o)) >= againAfter(o.Tells):
			o = f.tellAnswer(o, now)
		default:
			continue
		}
		f.updateAnswer(o)
	}
}

// pageUntaken is pages.Untaken; tests replace it.
var pageUntaken = pages.Untaken

// answerTakenOff is true once page holds no untaken answer: the admiral, or
// an agent it handed the answer to, ran `artifact answer`, so the answer
// stops coming back to the admiral. A page that can't be read counts as untaken.
func (f *Fleet) answerTakenOff(ctx context.Context, page string) bool {
	untaken, err := pageUntaken(ctx, page)
	if err != nil {
		logx.For("pages").Debug("page answer state unknown", "page", page, "err", err)
		return false
	}
	return !untaken
}

func lastTouch(o pages.Open) time.Time {
	if o.Told.After(o.RoutedAt) {
		return o.Told
	}
	return o.RoutedAt
}

// againAfter is the wait before the tell after tells: answerAgain, doubled
// per tell after the first, at most answerAgainMax.
func againAfter(tells int) time.Duration {
	d := answerAgain
	for range max(tells-1, 0) {
		if d *= 2; d >= answerAgainMax {
			return answerAgainMax
		}
	}
	return d
}

// saveAnswer writes o, keeping a newer answer the page got meanwhile.
func (f *Fleet) saveAnswer(o pages.Open) {
	f.writeAnswer(o, func(cur pages.Open, ok bool) bool { return !ok || cur.T <= o.T })
}

// updateAnswer writes o only while that answer is still open, so one
// closed (fleet_note done) or replaced while it was followed up stays so.
func (f *Fleet) updateAnswer(o pages.Open) {
	f.writeAnswer(o, func(cur pages.Open, ok bool) bool { return ok && cur.T == o.T })
}

func (f *Fleet) writeAnswer(o pages.Open, keep func(cur pages.Open, ok bool) bool) {
	err := pages.UpdateOpen(f.Home, func(m map[string]pages.Open) error {
		if cur, ok := m[o.Page]; keep(cur, ok) {
			m[o.Page] = o
		}
		return nil
	})
	if err != nil {
		logx.For("pages").Error("open answer not saved", "page", o.Page, "err", err)
	}
}

func (f *Fleet) closeAnswer(o pages.Open, why string) {
	if _, _, err := pages.CloseOpen(f.Home, o.Page); err != nil {
		logx.For("pages").Error("open answer not closed", "page", o.Page, "err", err)
		return
	}
	logx.For("pages").Info("open answer closed", "page", o.Page, "why", why)
}

// CloseItem is fleet_note done=<ref> and `fleet note --done`: an open
// answer when ref is "page:<page>" (ADR-268), an agent's open question or
// blocked report when ref names an agent on the board (closeAsk), else a
// todo item (DoneItem). It returns the reply line and logs a "done" note
// from admiral.
func (f *Fleet) CloseItem(admiral, agent, ref, text string) (string, error) {
	if line, ok, err := f.closeAsk(admiral, ref, text); ok || err != nil {
		return line, err
	}
	if !strings.HasPrefix(ref, pages.KeyPrefix) {
		it, already, err := f.doneItem(admiral, agent, ref, text)
		if err != nil {
			return "", err
		}
		f.tickClosed(admiral, it.ID())
		if already != "" {
			return "task [" + it.ID() + "] " + it.Description + " was already closed (" + already + "); noted", nil
		}
		return "closed task [" + it.ID() + "] " + it.Description, nil
	}
	o, ok, err := pages.CloseOpen(f.Home, ref)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("no open answer %s", ref)
	}
	line := fmt.Sprintf("done [%s] %q", o.Key(), o.Line)
	if t := strings.TrimSpace(text); t != "" {
		line += " -- " + t
	}
	return "closed answer [" + o.Key() + "]", supervisor.AppendNoteBy(f.Home, admiral, agent, line)
}

// pageAuthorOf is the agent that published page with `fleet page publish`
// or registered it with `fleet page register` (deck.SavePage), "" when
// fleet does not know.
func (f *Fleet) pageAuthorOf(page string) string {
	s, _, _ := deck.FindPage(f.Home, page)
	return s.Author
}

// answerSpawnFrom is where and how a fresh agent for page's answer runs:
// who's closed record, else what the saved page kept of who at publish
// (closed records go after board.ClosedKeep), and the page's brief file,
// taken off the deck first so it stays where the agent is told it is.
func (f *Fleet) answerSpawnFrom(b *board.Board, who, page string) (board.Agent, string, error) {
	saved, brief, found := deck.FindPage(f.Home, page)
	if found {
		if to, err := deck.DropPage(f.Home, page, time.Now()); err != nil {
			logx.For("pages").Warn("answered page left on the deck", "page", page, "err", err)
		} else if to != "" {
			brief = to
		}
	}
	rec := board.Agent{Name: who, Dir: saved.Dir, Profile: saved.Profile, Card: saved.Card}
	if c, ok := b.AnyClosed(who); ok {
		rec = c.Agent
	}
	if rec.Dir == "" {
		return rec, "", fmt.Errorf("no record of where %q ran", who)
	}
	if _, err := os.Stat(rec.Dir); err != nil {
		return rec, "", fmt.Errorf("dir of %s: %w", who, err)
	}
	return rec, brief, nil
}

// answerName is a free agent name for page's answer: "ans-<page>" cut to
// fit, with a number when taken.
func (f *Fleet) answerName(page string) string {
	base := nameBadRe.ReplaceAllString("ans-"+strings.TrimPrefix(page, "decide-"), "-")
	if len(base) > 28 {
		base = base[:28]
	}
	b := f.Store.Load()
	name := base
	for n := 2; ; n++ {
		if _, on := b.Agents[name]; !on {
			if _, closed := b.AnyClosed(name); !closed {
				return name
			}
		}
		name = fmt.Sprintf("%s-%d", base, n)
	}
}

// AnswerPrompt is what the agent an answer goes to is told: the answer,
// how to take it off the page, and that it stays open until it reports
// done. brief is the page's saved brief for a fresh agent, "" otherwise.
func AnswerPrompt(o pages.Open, brief string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The user answered your page %s at %s: %q.\n", o.Page, o.Sent().Format("15:04"), o.Line)
	if brief != "" {
		fmt.Fprintf(&b, "You are a fresh agent: the agent that published the page has closed. The page's brief (what was asked, the options, the context) is in %s.\n", brief)
	}
	fmt.Fprintf(&b, "Take it with `artifact answer %s` so the page shows it was received, do the work the answer asks for, then report done. Fleet keeps this answer open, and tells the admiral, until you report done.", o.Page)
	return b.String()
}

// PageAnswerText is the admiral's report for an answer no agent has: what
// the user picked, how long it has waited and how to close it.
func PageAnswerText(o pages.Open, now time.Time) string {
	again := ""
	if o.Tells > 0 {
		again = fmt.Sprintf(", still open after %s", now.Sub(o.Sent()).Round(time.Minute))
	}
	return fmt.Sprintf("answer from page %s (sent %s%s): %q. Top priority: take it with `artifact answer %s`, act on it or hand it to an agent, then fleet_note done=%s",
		o.Page, o.Sent().Format("15:04"), again, o.Line, o.Page, o.Key())
}

// closeAsk marks the open question or blocked report of the board agent
// name as handled by the admiral (board.Agent.AskHandled, ADR-90 (f)): it
// acted on the ask itself (a route, a pin, a page) instead of a send, so the
// agent no longer waits on the user. ok is false when no agent has that name.
func (f *Fleet) closeAsk(admiral, name, text string) (line string, ok bool, err error) {
	var r board.Report
	err = f.Store.Update(func(b *board.Board) error {
		a, found := b.Agents[name]
		if !found {
			return nil
		}
		ok = true
		if !a.OpenAsk() {
			return fmt.Errorf("%s has no open question or blocked report to close", name)
		}
		a.AskHandled = time.Now()
		r = *a.Report
		return nil
	})
	if err != nil || !ok {
		return "", ok, err
	}
	note := fmt.Sprintf("done [%s] %s: %s", name, r.State, firstLine(r.Summary))
	if t := strings.TrimSpace(text); t != "" {
		note += " -- " + t
	}
	return "closed " + name + "'s open " + r.State, true, supervisor.AppendNoteBy(f.Home, admiral, name, note)
}

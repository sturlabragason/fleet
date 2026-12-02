package fleet

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/followup"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// The follow-up pass (ADR-268) runs off the page-answer check's goroutine
// at most once a followupEvery, and only while the user pressed a key in the
// fleet session within followupActive: a list nobody reads is not news.
var (
	followupEvery  = 45 * time.Minute
	followupActive = 15 * time.Minute
)

const (
	// followStall is how long work sits before it counts as stalled.
	followStall = time.Hour
	// followRelease is how old an unreleased pushed commit may get.
	followRelease = 24 * time.Hour
	// followFresh is how far back an open user request is followed up.
	followFresh = 72 * time.Hour
	followMax   = 8
	followName  = "followup"
)

// followUp runs a due pass and reports the stalled work to the admiral
// when something in it is new; the threads extension resurfaces each new
// stall's thread.
func (f *Fleet) followUp(ctx context.Context, now time.Time) {
	if !followup.Due(f.Home, now, followupEvery) || !f.userActive(now) {
		return
	}
	items := f.followItems(ctx, now)
	news, err := followup.News(f.Home, items, now)
	if err != nil {
		logx.For(followName).Warn("follow-up state not saved", "err", err)
	}
	if len(news) == 0 {
		return
	}
	for _, it := range news {
		if it.Thread == "" {
			continue
		}
		if err := f.ThreadAction(it.Thread, ThreadResurface, it.Stuck+"; next: "+it.Next); err != nil && !errors.Is(err, ErrNoThreads) {
			logx.For(followName).Warn("thread not resurfaced", "thread", it.Thread, "err", err)
		}
	}
	if err := f.ReportToAdmiral(mail.Admiral, followName, "progress", followup.Render(items, now, followMax)); err != nil {
		logx.For(followName).Error("follow-up not reported", "err", err)
	}
}

// userActive reports whether a client of the fleet session pressed a key
// within followupActive.
func (f *Fleet) userActive(now time.Time) bool {
	out, err := f.T.Run("list-clients", "-F", "#{client_activity}")
	if err != nil {
		return false
	}
	for l := range strings.Lines(out) {
		if s, err := strconv.ParseInt(strings.TrimSpace(l), 10, 64); err == nil && now.Sub(time.Unix(s, 0)) < followupActive {
			return true
		}
	}
	return false
}

// followItems is every stall fleet can see: agents, their branches, the
// repos they work in, the user's open requests and the extensions' items.
func (f *Fleet) followItems(ctx context.Context, now time.Time) []followup.Item {
	b := f.Store.Load()
	var items []followup.Item
	var done []*board.Agent
	for _, a := range b.Sorted() {
		if it, ok := agentStall(a, now); ok {
			items = append(items, it)
		}
		if a.Report != nil && a.Report.State == "done" {
			done = append(done, a)
		}
	}
	for _, c := range b.ClosedRecords() {
		a := c.Agent
		done = append(done, &a)
	}
	items = append(items, unmerged(done, now)...)
	items = append(items, repoStalls(ctx, done, now)...)
	items = append(items, f.requestStalls(now)...)
	for _, e := range exts {
		if e.Followup != nil {
			items = append(items, e.Followup(f)...)
		}
	}
	return items
}

// agentStall is a live agent that has sat for followStall: queued, waiting
// on a blocked or question report, or stopped without one.
func agentStall(a *board.Agent, now time.Time) (followup.Item, bool) {
	it := followup.Item{Key: "agent:" + a.Name, Area: areaOf(a), What: whatOf(a), Stage: followup.Running}
	switch r := a.Report; {
	case a.Status == string(status.Queued) && now.Sub(a.Created) >= followStall:
		it.Stage, it.Stuck, it.Since = followup.Requested, "queued, not started", a.Created
		it.Next = "free a working slot, or close it if it is no longer wanted"
	case a.Status == string(status.Idle) && r != nil && (r.State == "blocked" || r.State == "question") && now.Sub(r.At) >= followStall:
		it.Stuck, it.Since = "its "+r.State+" is unanswered", r.At
		it.Next = "answer it from fleet_reports, or ask the user if only they know"
	case a.NoReport(now) && now.Sub(a.StatusSince) >= followStall:
		it.Stuck, it.Since = "stopped without a report", a.StatusSince
		it.Next = "fleet_peek it, then send it on or close it"
	default:
		return it, false
	}
	return it, true
}

// unmerged is each agent among done (reported done, or closed) whose
// fleet branch still exists with work main does not have.
func unmerged(done []*board.Agent, now time.Time) []followup.Item {
	byRepo := map[string][]*board.Agent{}
	for _, a := range done {
		if w := a.Worktree; w != nil && w.Branch != "" && w.Repo != "" {
			if _, err := gitOut(w.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+w.Branch); err == nil {
				byRepo[w.Repo] = append(byRepo[w.Repo], a)
			}
		}
	}
	var items []followup.Item
	for repo, as := range byRepo {
		revs := make([]string, len(as))
		for i, a := range as {
			revs[i] = a.Worktree.Branch
		}
		for i, merged := range worktree.MergedAll(repo, revs) {
			a := as[i]
			if merged {
				continue
			}
			since := a.StatusSince
			if a.Report != nil {
				since = a.Report.At
			}
			if now.Sub(since) < followStall {
				continue
			}
			stage := followup.Running
			if a.Report != nil && a.Report.State == "done" {
				stage = followup.Done
			}
			items = append(items, followup.Item{Key: "branch:" + repo + ":" + a.Worktree.Branch, Area: areaOf(a), What: whatOf(a),
				Stage: stage, Stuck: a.Worktree.Branch + " not merged", Since: since,
				Next: "fleet merge it from " + a.Worktree.Path + ", or resume " + a.Name + " to finish it"})
		}
	}
	return items
}

// repoStalls is, per repo the done agents worked in, a main with commits
// not pushed for followStall, and a pushed main with commits since its
// newest v* tag for followRelease.
func repoStalls(ctx context.Context, done []*board.Agent, now time.Time) []followup.Item {
	seen := map[string]bool{}
	var items []followup.Item
	for _, a := range done {
		if a.Worktree == nil || a.Worktree.Repo == "" || seen[a.Worktree.Repo] {
			continue
		}
		repo := a.Worktree.Repo
		seen[repo] = true
		if ctx.Err() != nil {
			break
		}
		area := filepath.Base(repo)
		if n, at := oldest(repo, "main@{u}..main"); n > 0 && now.Sub(at) >= followStall {
			items = append(items, followup.Item{Key: "repo:" + repo + ":push", Area: area, What: "main (" + strconv.Itoa(n) + " commits)",
				Stage: followup.Merged, Stuck: "not pushed", Since: at,
				Next: "push main when CI is green (the repo's release or publish step)"})
		}
		tag, err := gitOut(repo, "describe", "--tags", "--abbrev=0", "--match", "v*", "main@{u}")
		if tag = strings.TrimSpace(tag); err != nil || tag == "" {
			continue
		}
		if n, at := oldest(repo, tag+"..main@{u}"); n > 0 && now.Sub(at) >= followRelease {
			items = append(items, followup.Item{Key: "repo:" + repo + ":release", Area: area, What: "main (" + strconv.Itoa(n) + " commits)",
				Stage: followup.Pushed, Stuck: "not released since " + tag, Since: at,
				Next: "cut a release (the repo's release skill)"})
		}
	}
	return items
}

// oldest is how many commits are in rng and when the oldest was made.
func oldest(repo, rng string) (int, time.Time) {
	out, err := gitOut(repo, "log", "--format=%ct", rng)
	if err != nil {
		return 0, time.Time{}
	}
	ls := strings.Fields(out)
	if len(ls) == 0 {
		return 0, time.Time{}
	}
	s, _ := strconv.ParseInt(ls[len(ls)-1], 10, 64)
	return len(ls), time.Unix(s, 0)
}

// requestStalls is the user's open requests from the last followFresh
// that waited followStall with no live agent among their sessions.
func (f *Fleet) requestStalls(now time.Time) []followup.Item {
	var open []todo.Item
	if _, err := TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		open, err = st.Admiral(c, board.Main)
		return err
	}); err != nil {
		logx.For(followName).Warn("open requests not read", "err", err)
		return nil
	}
	live := f.Store.Load().Agents
	var items []followup.Item
	for _, it := range open {
		if it.Kind != todo.Request || now.Sub(it.Entry) < followStall || now.Sub(it.Entry) > followFresh {
			continue
		}
		if slices.ContainsFunc(it.Sessions, func(c todo.Contributor) bool { _, ok := live[c.Name]; return ok }) {
			continue
		}
		area := it.Ctx
		if area == "" {
			area = "requests"
		}
		items = append(items, followup.Item{Key: "todo:" + it.ID(), Area: area, What: it.Description,
			Stage: followup.Requested, Stuck: "no agent on it", Since: it.Entry,
			Next: "spawn an agent for it, or fleet_note done=" + it.ID() + " if it is done or dropped"})
	}
	return items
}

func areaOf(a *board.Agent) string {
	switch {
	case a.Card != nil && a.Card.Route != "":
		return a.Card.Route
	case a.Worktree != nil && a.Worktree.Repo != "":
		return filepath.Base(a.Worktree.Repo)
	}
	return filepath.Base(a.Dir)
}

func whatOf(a *board.Agent) string {
	if a.Card != nil && a.Card.Goal != "" {
		return a.Name + " (" + a.Card.Goal + ")"
	}
	return a.Name
}

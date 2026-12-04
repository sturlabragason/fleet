package threads

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/timew"
)

// sourceTimeout bounds one source; a slow one becomes a View.Note.
var sourceTimeout = 5 * time.Second

// agentRec is a fleet agent from the board (live) or a closed record.
type agentRec struct {
	Name, Dir, Repo, Branch, Goal, Profile, Status, SessionID string
	Live, Parked                                              bool
	Created, At                                               time.Time
}

// branchRec is an unmerged fleet/* branch, or with Ahead the main
// checkout's branch holding commits its upstream does not have.
type branchRec struct {
	Repo, Branch string
	At           time.Time
	Ahead        int
}

type noteRec struct {
	At        time.Time
	Who, Text string
}

// inputs is everything derive reads; gather fills it, tests build it.
type inputs struct {
	Home     string // fleet home: sessions in it are the admiral's, not threads
	Agents   []agentRec
	Reports  []recall.Msg
	Notes    []noteRec
	Branches []branchRec     // unmerged fleet/* branches
	Scanned  map[string]bool // repos whose branches were read: a branch not listed there is merged
	Sessions []recall.Session
	Leads    map[string]string // squad worker -> its lead: whose inbox its reports went to
	Timew    []timew.Interval  // today's intervals; nil when unknown
	Problems []string          // a source that failed or is off
	Failed   map[string]bool   // sources that failed or timed out, by name
}

// gather reads every source under home since since, each bounded by
// sourceTimeout. It never fails; a failed source is a Problem.
func gather(ctx context.Context, home string, since, now time.Time) inputs {
	in := inputs{Home: home, Scanned: map[string]bool{}, Failed: map[string]bool{}}
	sessions := sessionsFn // read once: a late source must not race a test swapping it
	var mu sync.Mutex
	var wg sync.WaitGroup
	// run calls fn with a deadline; its result is applied (under mu) only
	// when it came back in time, so a late source never races the caller.
	run := func(name string, fn func(context.Context) (func(), error)) {
		wg.Go(func() {
			c, cancel := context.WithTimeout(ctx, sourceTimeout)
			defer cancel()
			type res struct {
				apply func()
				err   error
			}
			done := make(chan res, 1)
			go func() { a, err := fn(c); done <- res{a, err} }()
			select {
			case r := <-done:
				mu.Lock()
				defer mu.Unlock()
				if r.err != nil {
					in.Problems = append(in.Problems, name+": "+firstLine(r.err.Error()))
					in.Failed[name] = true
				}
				if r.apply != nil {
					r.apply()
				}
			case <-c.Done():
				mu.Lock()
				defer mu.Unlock()
				in.Problems = append(in.Problems, name+": no answer in "+sourceTimeout.String())
				in.Failed[name] = true
			}
		})
	}
	run("board", func(context.Context) (func(), error) {
		a, err := readBoard(home)
		return func() { in.Agents = a }, err
	})
	run("reports", func(context.Context) (func(), error) {
		if _, err := os.Stat(home); err != nil {
			return nil, err
		}
		r := recall.Reports(home)
		return func() { in.Reports = r }, nil
	})
	run("squads", func(context.Context) (func(), error) {
		l, err := readLeads(home, since)
		return func() { in.Leads = l }, err
	})
	run("notes", func(context.Context) (func(), error) {
		n, err := readNotes(filepath.Join(home, "decisions.log"))
		return func() { in.Notes = n }, err
	})
	run("sessions", func(c context.Context) (func(), error) {
		s, err := sessions(c, since)
		if errors.Is(err, recall.ErrNoCass) {
			return nil, errors.New("cass is not installed or off; sessions outside fleet are not included")
		}
		return func() { in.Sessions = s }, err
	})
	run("timew", func(c context.Context) (func(), error) {
		cl, err := timew.Open()
		if err != nil {
			return nil, nil //nolint:nilerr // time today is optional; fleet doctor names it
		}
		v, err := cl.Export(c, timew.Midnight(now), now)
		return func() { in.Timew = v }, err
	})
	wg.Wait()

	// Branches need the repos the agents and their sessions worked in.
	for _, r := range repos(in.Agents, in.Sessions) {
		run("git "+filepath.Base(r), func(c context.Context) (func(), error) {
			bs, err := unmerged(c, r)
			if err != nil {
				return nil, err
			}
			return func() { in.Branches = append(in.Branches, bs...); in.Scanned[r] = true }, nil
		})
	}
	wg.Wait()
	return in
}

// sessionsFn is recall.Sessions; tests swap it.
var sessionsFn = recall.Sessions

func readBoard(home string) ([]agentRec, error) {
	b, err := board.NewStore(home).LoadChecked()
	if err != nil {
		return nil, err
	}
	var out []agentRec
	for _, a := range b.Agents {
		r := fromAgent(a)
		r.Live, r.Parked, r.At = true, a.Status == string(status.Parked), latest(a.LastChange, a.StatusSince, a.Created)
		out = append(out, r)
	}
	for _, c := range b.ClosedRecords() {
		r := fromAgent(&c.Agent)
		r.At = c.At
		out = append(out, r)
	}
	return out, nil
}

func fromAgent(a *board.Agent) agentRec {
	r := agentRec{Name: a.Name, Dir: a.Dir, Goal: a.Goal, Profile: a.Profile, Status: a.Status, SessionID: a.SessionID, Created: a.Created}
	if a.Card != nil && a.Card.Goal != "" {
		r.Goal = a.Card.Goal
	}
	if w := a.Worktree; w != nil {
		r.Branch, r.Repo = w.Branch, w.Repo
	}
	if r.Repo == "" {
		r.Repo = repoOf(a.Dir)
	}
	return r
}

// repoOf is <repo> for a <repo>.wt/<name> dir, "" otherwise.
func repoOf(dir string) string {
	d := filepath.ToSlash(dir)
	if i := strings.Index(d, ".wt/"); i > 0 {
		return filepath.FromSlash(d[:i])
	}
	return ""
}

// repos are the git repos fleet agents worked in that exist on disk.
func repos(as []agentRec, ss []recall.Session) []string {
	seen := map[string]bool{}
	var out []string
	add := func(r string) {
		if r == "" || seen[r] {
			return
		}
		seen[r] = true
		if fi, err := os.Stat(filepath.Join(r, ".git")); err == nil && fi != nil {
			out = append(out, r)
		}
	}
	for _, a := range as {
		add(a.Repo)
	}
	for _, s := range ss {
		if s.Agent != "" {
			add(repoOf(s.Dir))
		}
	}
	return out
}

// unmerged lists repo's fleet/* branches not merged into the main
// checkout's branch, with their tip's commit time, and that branch itself
// when it is ahead of its upstream.
func unmerged(ctx context.Context, repo string) ([]branchRec, error) {
	base, err := git(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return nil, err
	}
	base = strings.TrimSpace(base)
	if base == "" || base == "HEAD" {
		return nil, fmt.Errorf("%s: no branch checked out", filepath.Base(repo))
	}
	out, err := git(ctx, repo, "for-each-ref", "--no-merged="+base, "--format=%(refname:short)\t%(committerdate:unix)\t%(upstream:track)", "refs/heads/fleet/")
	if err != nil {
		return nil, err
	}
	var bs []branchRec
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "\t")
		if len(f) < 2 {
			continue
		}
		// fleet deletes the pushed branch only after the merge; a [gone]
		// upstream is merged even when main was rewritten since.
		if len(f) > 2 && f[2] == "[gone]" {
			continue
		}
		name, ts := f[0], f[1]
		sec, _ := strconv.ParseInt(ts, 10, 64)
		bs = append(bs, branchRec{Repo: repo, Branch: name, At: time.Unix(sec, 0)})
	}
	if b, ok := unpushed(ctx, repo, base); ok {
		bs = append(bs, b)
	}
	return bs, nil
}

// unpushed is base when it has commits its upstream lacks. No upstream is
// no signal, not an error: a local-only repo has nothing to push to.
func unpushed(ctx context.Context, repo, base string) (branchRec, bool) {
	out, err := git(ctx, repo, "rev-list", "--count", "@{upstream}..HEAD")
	if err != nil {
		return branchRec{}, false
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	if n == 0 {
		return branchRec{}, false
	}
	ts, err := git(ctx, repo, "log", "-1", "--format=%ct")
	if err != nil {
		return branchRec{}, false
	}
	sec, _ := strconv.ParseInt(strings.TrimSpace(ts), 10, 64)
	return branchRec{Repo: repo, Branch: base, At: time.Unix(sec, 0), Ahead: n}, true
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %s", args[0], firstLine(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}

// readLeads reads which agent each squad worker reported to: a report
// in mail/<lead>/inbox.jsonl, where lead is an agent, not an admiral.
func readLeads(home string, since time.Time) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(home, "mail", "*", "inbox.jsonl"))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	at := map[string]time.Time{}
	for _, p := range paths {
		lead := filepath.Base(filepath.Dir(p))
		if notAgent(lead) {
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var m struct {
				From, Kind string
				T          time.Time
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.Kind != "report" || m.From == lead || notAgent(m.From) || m.T.Before(since) {
				continue
			}
			// A reused name belongs to the squad it reported to last.
			if m.T.After(at[m.From]) {
				out[m.From], at[m.From] = lead, m.T
			}
		}
		f.Close()
	}
	return out, nil
}

// readNotes reads decisions.log: "2006-01-02T15:04 [agent] text".
func readNotes(path string) ([]noteRec, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []noteRec
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		ts, rest, ok := strings.Cut(sc.Text(), " ")
		t, err := time.ParseInLocation("2006-01-02T15:04", ts, time.Local)
		if !ok || err != nil {
			continue
		}
		n := noteRec{At: t, Text: rest}
		if strings.HasPrefix(rest, "[") {
			if i := strings.Index(rest, "] "); i > 0 {
				n.Who, n.Text = rest[1:i], rest[i+2:]
			}
		}
		out = append(out, n)
	}
	return out, sc.Err()
}

func latest(ts ...time.Time) time.Time {
	var m time.Time
	for _, t := range ts {
		if t.After(m) {
			m = t
		}
	}
	return m
}

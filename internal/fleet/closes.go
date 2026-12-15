package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/timew"
	"github.com/sturlabragason/fleet/internal/todo"
)

// A closeCheck reads the fact a close condition names (ADR-308): the
// evidence and true when it holds. An error leaves the item open.
type closeCheck func(ctx context.Context, f *Fleet, arg string, it todo.Item) (evidence string, met bool, err error)

var closeChecks = map[string]closeCheck{
	todo.CloseTimer: timerStopped,
	todo.ClosePush:  pushed,
	todo.CloseAgent: agentFinished,
	todo.ClosePage:  pageAnswered,
	todo.CloseTask:  taskCompleted,
}

// closeBudget bounds the reads of one plan inside todo.Do's timeout.
const closeBudget = 2 * time.Second

// closeEvery bounds how often the poll and the briefs read the facts.
const closeEvery = time.Minute

var closeLast = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// closePlan is the archive of the open items whose close condition holds,
// each with its evidence; nil when admiral's facts were read under
// closeEvery ago.
func (f *Fleet) closePlan(ctx context.Context, admiral string, open []todo.Item, now time.Time) []todo.Archive {
	closeLast.Lock()
	if now.Sub(closeLast.at[admiral]) < closeEvery {
		closeLast.Unlock()
		return nil
	}
	closeLast.at[admiral] = now
	closeLast.Unlock()
	ctx, cancel := context.WithTimeout(ctx, closeBudget)
	defer cancel()
	var plan []todo.Archive
	for _, it := range open {
		kind, arg, ok := todo.Cond(it)
		if !ok {
			continue
		}
		if ctx.Err() != nil {
			break // the rest on the next poll
		}
		ev, met, err := closeChecks[kind](ctx, f, arg, it)
		if err != nil {
			logx.For("todo").Debug("close condition unreadable", "item", it.ID(), "close", kind+":"+arg, "err", err)
			continue
		}
		if met {
			plan = append(plan, todo.Archive{Item: it, Reason: "auto-closed: " + ev})
		}
	}
	return append(plan, f.outdatedPlan(admiral, open, plan, now)...)
}

// outdatedPlan is the archive of the open asks and promises the user's
// messages since invalidate (ADR-339): time-bound ones whose event is over,
// and ones the user said are done. Each is restorable and its evidence is
// noted on it and listed in the brief.
func (f *Fleet) outdatedPlan(admiral string, open []todo.Item, planned []todo.Archive, now time.Time) []todo.Archive {
	if !slices.ContainsFunc(open, func(it todo.Item) bool { return it.Kind == todo.Ask || it.Kind == todo.Promise }) {
		return nil
	}
	said := f.userSaid(admiral, open)
	var plan []todo.Archive
	for _, it := range open {
		if slices.ContainsFunc(planned, func(a todo.Archive) bool { return a.Item.UUID == it.UUID }) {
			continue
		}
		if ev, ok := todo.Outdated(it, said, now); ok {
			plan = append(plan, todo.Archive{Item: it, Reason: ev})
		}
	}
	if len(plan) == 0 {
		return nil
	}
	restored, err := todo.RestoredOutdated(f.ArchiveFile())
	if err != nil {
		logx.For("todo").Warn("read restored items", "admiral", admiral, "err", err)
		return nil // unsure which were overruled: archive none
	}
	return slices.DeleteFunc(plan, func(a todo.Archive) bool { return restored[a.Item.UUID] })
}

// timerStopped holds when no interval is open and one ended after the item
// was filed: a timer that ran on after the ask, then stopped.
func timerStopped(ctx context.Context, _ *Fleet, arg string, it todo.Item) (string, bool, error) {
	if arg != "stopped" {
		return "", false, fmt.Errorf("timer:%s: only timer:stopped", arg)
	}
	c, err := timew.Open()
	if err != nil {
		return "", false, fmt.Errorf("timew: %w", err)
	}
	now := time.Now()
	ivs, err := c.Export(ctx, now.Add(-48*time.Hour), now)
	if err != nil {
		return "", false, fmt.Errorf("timew export: %w", err)
	}
	var last time.Time
	for _, iv := range ivs {
		if iv.End.IsZero() {
			return "", false, nil
		}
		if iv.End.After(last) {
			last = iv.End
		}
	}
	if !last.After(it.Entry) {
		return "", false, nil
	}
	return "no open timewarrior interval, last ended " + last.Local().Format("2006-01-02 15:04"), true, nil
}

// pushed holds when the repo's upstream main moved since the item was
// filed (pinClose kept its commit) and contains local main.
func pushed(ctx context.Context, _ *Fleet, arg string, _ todo.Item) (string, bool, error) {
	dir, pin, ok := cutLast(arg, "@")
	if !ok {
		return "", false, fmt.Errorf("push:%s has no upstream commit from filing", arg)
	}
	up, err := gitCtx(ctx, dir, "rev-parse", "main@{upstream}")
	if err != nil {
		return "", false, fmt.Errorf("upstream of main in %s: %w", dir, err)
	}
	if up == pin {
		return "", false, nil
	}
	_, err = gitCtx(ctx, dir, "merge-base", "--is-ancestor", "main", up)
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) && ee.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("compare main with its upstream in %s: %w", dir, err)
	}
	return fmt.Sprintf("upstream main of %s moved to %.8s and contains main", dir, up), true, nil
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// gitCtx runs git in dir under ctx and returns its trimmed output.
func gitCtx(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// pinClose is the stored form of condition c for a new item: a push
// condition gets its repo's absolute dir and its upstream main now, so it
// holds only after a push that comes later.
func pinClose(ctx context.Context, c string) (string, error) {
	kind, arg, err := todo.ParseClose(c)
	if err != nil || kind != todo.ClosePush {
		return todo.CloseValue(kind, arg), err
	}
	if rest, ok := strings.CutPrefix(arg, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("home dir: %w", err)
		}
		arg = filepath.Join(home, rest)
	}
	up, err := gitCtx(ctx, arg, "rev-parse", "main@{upstream}")
	if err != nil {
		return "", fmt.Errorf("close push:%s: no upstream of main: %w", arg, err)
	}
	return todo.CloseValue(kind, arg+"@"+up), nil
}

func agentFinished(_ context.Context, f *Fleet, arg string, it todo.Item) (string, bool, error) {
	b := f.Store.Load()
	if a, ok := b.Agents[arg]; ok {
		if r := a.Report; r != nil && r.State == "done" && r.At.After(it.Entry) {
			return "agent " + arg + " reported done", true, nil
		}
		return "", false, nil
	}
	if c, ok := b.AnyClosed(arg); ok && c.At.After(it.Entry) {
		return "agent " + arg + " closed", true, nil
	}
	return "", false, nil
}

func pageAnswered(ctx context.Context, _ *Fleet, arg string, it todo.Item) (string, bool, error) {
	ok, err := pages.AnsweredSince(ctx, arg, it.Entry)
	if err != nil || !ok {
		return "", false, err
	}
	return "page " + arg + " has an answer", true, nil
}

func taskCompleted(ctx context.Context, _ *Fleet, arg string, _ todo.Item) (string, bool, error) {
	c, err := taskcli.Open()
	if err != nil {
		return "", false, fmt.Errorf("task: %w", err)
	}
	ts, err := c.Export(ctx, arg)
	if err != nil {
		return "", false, fmt.Errorf("task %s: %w", arg, err)
	}
	if len(ts) != 1 || ts[0].Status != "completed" || !strings.HasPrefix(ts[0].UUID, arg) {
		return "", false, nil
	}
	return "task " + ts[0].UUID[:min(8, len(ts[0].UUID))] + " completed", true, nil
}

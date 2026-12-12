package fleet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Task cards (DESIGN §18 #5/#6, ADR-43). A spawn may attach a goal, a
// done-check (command + expected exit code) and a result file. The card is
// board data, the agent is told about it in its first prompt, and fleet runs
// the done-check itself when the agent reports done.

// DefaultResult is the result file a carded agent is told to write, relative
// to its dir (DESIGN §18 #6). An agent without a worktree of its own shares
// its dir, so it gets SharedResult instead (see ResultFor).
const DefaultResult = "result.md"

// SharedResult is the default result file of an agent that shares its dir:
// one per agent, so agents in one dir do not overwrite each other's.
func SharedResult(name string) string { return "result-" + name + ".md" }

// ResultFor fixes a card's default result file once the spawn knows whether
// the agent got a worktree of its own: without one, the default becomes
// SharedResult(name). Any other result file is kept. It returns a copy and
// never changes c.
func ResultFor(c *board.Card, name string, ownWorktree bool) *board.Card {
	if c == nil || ownWorktree || c.Result != DefaultResult {
		return c
	}
	n := *c
	n.Result = SharedResult(name)
	return &n
}

// CheckTimeout bounds one done-check run. A check that outlives it fails
// with "timed out", so a hanging command never holds an agent open.
var CheckTimeout = 2 * time.Minute

// checkWaitDelay is how long a killed check may take to let go of its
// output pipe before Run gives up on it.
const checkWaitDelay = 2 * time.Second

// MaxCheckOut caps the done-check output kept on the board, in runes.
const MaxCheckOut = 2000

// NormalizeCard trims a card and fills its defaults; it returns nil when
// nothing was asked for, so "no card" stays one value everywhere. Checked is
// always cleared: a fresh spawn has not been checked.
func NormalizeCard(c *board.Card) *board.Card {
	if c == nil {
		return nil
	}
	n := board.Card{
		Goal:   strings.TrimSpace(c.Goal),
		Check:  strings.TrimSpace(c.Check),
		Want:   c.Want,
		Result: strings.TrimSpace(c.Result),
		Route:  strings.TrimSpace(c.Route),
		Stage:  c.Stage,

		BurnUntil: c.BurnUntil,
		Args:      c.Args,
	}
	for _, m := range c.May {
		if m = strings.TrimSpace(m); m != "" {
			n.May = append(n.May, m)
		}
	}
	if n.Goal == "" && n.Check == "" && n.Result == "" && len(n.May) == 0 {
		return nil
	}
	if n.Result == "" {
		n.Result = DefaultResult
	}
	return &n
}

// NoCheck as a spawn's check opts out of the repo's default done-check
// (ADR-202): the card then has no check, as before ADR-202.
const NoCheck = "none"

// RepoCheck gives a card the done-check of the repo holding dir when it names
// none (ADR-202): done_check in .fleet/repo.toml, else its merge_check. An
// explicit check wins, NoCheck clears the check, and a dir outside git or a
// repo without either key leaves the card as it is, as does a dir below the
// repo's top, where the check would run in the wrong place. A spawn without
// a card gets one holding only the check, so its done is judged by fleet,
// not by its own word. It returns a copy and never changes c.
func RepoCheck(c *board.Card, dir string) *board.Card {
	if c != nil && c.Check == NoCheck {
		n := *c
		n.Check = ""
		if n.Result == DefaultResult {
			n.Result = "" // NormalizeCard puts it back unless the card is now empty
		}
		return NormalizeCard(&n)
	}
	if c != nil && c.Check != "" {
		return c
	}
	// The check runs in dir, so it is the repo's only at the repo's top: a
	// subfolder (or a dir outside git) keeps the card as it is.
	top, err := worktree.TopLevel(dir)
	if abs, rerr := filepath.EvalSymlinks(dir); err != nil || rerr != nil || abs != top {
		return c
	}
	rc, err := worktree.LoadRepoConfig(dir)
	if err != nil {
		logx.For("fleet").Warn("repo done-check not read", "dir", dir, "err", err)
		return c
	}
	if rc.DoneCheck == "" || rc.DoneCheck == NoCheck {
		return c
	}
	n := board.Card{Result: DefaultResult}
	if c != nil {
		n = *c
	}
	n.Check = rc.DoneCheck
	return &n
}

// CardPrompt is the block appended to a carded agent's first prompt, so the
// agent knows the goal, the check fleet will run and where to write its
// result. "" when there is no card.
func CardPrompt(c *board.Card) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Task card\n")
	if c.Goal != "" {
		fmt.Fprintf(&b, "\nGoal: %s\n", c.Goal)
	}
	if c.Check != "" {
		fmt.Fprintf(&b, "\nDone-check: `%s`, run in your dir, must exit %d. fleet runs it itself when you report done and tells the admiral whether it passed, so run it yourself first.\n", c.Check, c.Want)
	}
	may := slices.DeleteFunc(slices.Clone(c.May), func(m string) bool { return m == ReviewOnly || m == ReadOnly })
	if len(may) > 0 {
		gate := ""
		// ADR-129: CI and the pre-merge checks are the gate, not the user.
		if slices.ContainsFunc(may, grantsMerge) {
			gate = " For merge-local, push-main and release the gate is green CI on your branch head and the pre-merge checks: once both pass, do it yourself. Release once per batch, through the release skill and its lock."
		}
		fmt.Fprintf(&b, "\nPermissions: you may %s without asking.%s Ask before anything else public or irreversible.\n", strings.Join(may, ", "), gate)
	}
	if slices.Contains(c.May, ReviewOnly) {
		b.WriteString("\nReview-only: commit your work on your own branch and report done with it unmerged. Do not merge or release, and push nothing but your own fleet/ branch; the user reviews it first.\n")
	}
	if IsReadOnly(c) {
		b.WriteString("\nRead-only: your tool refuses shell commands and file writes. Read, then put your answer in your report; write no result file.\n")
		return strings.TrimRight(b.String(), "\n")
	}
	fmt.Fprintf(&b, "\nResult file: write `%s` in your dir before you report done: what you changed, the branch and commit, what is left and any open questions. End it with `## Claims provenance`: each key claim on one line with its source, `[user: \"quote\", when]`, `[file: path:line]`, `[url: link]`, `[ran: command]`, `[relayed: agent]` or `[own inference]`; re-check a relayed or inferred claim before you build on it (ADR-331).\n", c.Result)
	return strings.TrimRight(b.String(), "\n")
}

// RunCheck runs a card's done-check in dir and reports the verdict. It never
// returns nil: a command that cannot start or does not finish is a failure
// with a reason.
func RunCheck(dir string, c *board.Card, timeout time.Duration) *board.Check {
	res := &board.Check{At: time.Now(), Cmd: c.Check, Want: c.Want, Code: -1}
	if c.Check == "" {
		res.Err = "no done-check"
		return res
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := sysx.ShellCommand(ctx, c.Check)
	cmd.Dir = dir
	// Its own process group, killed as a group: a check is usually a build
	// or a test run, and its children must not outlive the timeout or keep
	// the output pipe open past it.
	sysx.KillGroupOnCancel(cmd)
	cmd.WaitDelay = checkWaitDelay
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	res.Out = tailRunes(buf.String(), MaxCheckOut)
	var ee *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay):
		res.Err = "timed out after " + timeout.String()
	case err == nil:
		res.Code = 0
	case errors.As(err, &ee):
		res.Code = ee.ExitCode()
	default:
		res.Err = err.Error()
	}
	res.Pass = res.Err == "" && res.Code == res.Want
	return res
}

// tailRunes keeps the last n runes of s, marking what it cut.
func tailRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return "…" + string(r[len(r)-n+1:])
	}
	return s
}

// ResultPath is the absolute path of an agent's result file, and whether it
// was written: it exists and was modified after the agent was spawned, so a
// stale file from an earlier task does not count. ok is false when the agent
// has no card.
func ResultPath(a *board.Agent) (path string, written, ok bool) {
	if a == nil || a.Card == nil || a.Card.Result == "" {
		return "", false, false
	}
	path = a.Card.Result
	if !filepath.IsAbs(path) {
		path = filepath.Join(a.Dir, path)
	}
	st, err := os.Stat(path)
	written = err == nil && !st.IsDir() && (a.Created.IsZero() || st.ModTime().After(a.Created))
	return path, written, true
}

// CheckState is how an agent's done-check stands, in one line: its verdict
// once it has run, "running" while fleet runs it after a done report, else
// "not run yet". "" when the agent has no done-check.
func CheckState(a *board.Agent) string {
	if a == nil || a.Card == nil || a.Card.Check == "" {
		return ""
	}
	if ch := a.Card.Checked; ch != nil {
		return ch.Verdict() + " at " + ch.At.Format("2006-01-02 15:04:05")
	}
	if r := a.Report; r != nil && r.State == "done" {
		return "running"
	}
	return "not run yet"
}

// ResultFiles are the task-card result files of every agent on b: each agent
// writes its own, so they are never an overlap (#11).
func ResultFiles(b *board.Board) []string {
	var ps []string
	for _, a := range b.Agents {
		if p, _, ok := ResultPath(a); ok {
			ps = append(ps, p)
		}
	}
	return ps
}

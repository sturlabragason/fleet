package worktree

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// ConflictError is a rebase conflict outside the append-only files: a real
// overlap with another agent's work.
type ConflictError struct {
	Files     []string
	Worktrees []string
}

func (e *ConflictError) Error() string {
	m := fmt.Sprintf("conflict in %s", strings.Join(e.Files, ", "))
	if len(e.Worktrees) > 0 {
		m += "; also changed by " + strings.Join(e.Worktrees, ", ")
	}
	return m + " (rebase aborted)"
}

// Options configures Merge.
type Options struct {
	Dir     string                 // any directory inside the feature worktree
	Check   func(dir string) error // build/vet/test; nil skips
	Retries int                    // rebase-and-merge attempts when the base moves (default 3)
	Log     func(string)           // progress lines
	Ignore  []string               // absolute paths left out of the overlap, see NewPlan
	// AppendOnly are the files whose conflicts keep both sides, each with
	// whether the replayed side goes first (RepoConfig); nil is fleet's own.
	AppendOnly map[string]bool
}

// Merge rebases the current branch onto the base branch, runs the checks, and
// merges into the base checkout, rerunning the checks there (ADR-48). It
// resolves conflicts in the repo's append-only files by keeping both sides
// (Options.AppendOnly); any other conflict aborts the rebase and returns a
// *ConflictError. If the base moves while the checks run it starts over, up to
// Retries times. It never pushes and never removes the worktree.
func Merge(o Options) (*Plan, error) {
	p, err := NewPlan(o.Dir, o.Ignore...)
	if err != nil {
		return nil, err
	}
	logf := o.Log
	if logf == nil {
		logf = func(string) {}
	}
	if dirty, err := dirtyFiles(p.Dir); err != nil {
		return p, err
	} else if len(dirty) > 0 {
		return p, fmt.Errorf("%s has uncommitted changes: %s", p.Dir, strings.Join(dirty, ", "))
	}
	if len(p.BaseDirty) > 0 {
		return p, fmt.Errorf("%s", p.baseDirtyMsg())
	}
	tries := o.Retries
	if tries <= 0 {
		tries = 3
	}
	for attempt := 1; ; attempt++ {
		logf(fmt.Sprintf("rebasing %s onto %s", p.Branch, p.Base))
		if err := rebase(p, o.appendOnly(), logf); err != nil {
			return p, err
		}
		// The commit the rebase landed on, not the one read before it: the
		// base can move in that window without making this rebase stale.
		before, err := mergeBase(p.Dir, "HEAD", p.Base)
		if err != nil {
			return p, err
		}
		if o.Check != nil {
			logf("checks on " + p.Branch)
			if err := o.Check(p.Dir); err != nil {
				return p, fmt.Errorf("checks failed on %s: %w", p.Branch, err)
			}
		}
		moved, err := revParse(p.BaseDir, p.Base)
		if err != nil {
			return p, err
		}
		if moved != before {
			if attempt >= tries {
				return p, fmt.Errorf("%s moved during each of %d attempts; try again when the fleet is quieter", p.Base, tries)
			}
			logf(fmt.Sprintf("%s moved while the checks ran; retrying (%d/%d)", p.Base, attempt+1, tries))
			continue
		}
		logf(fmt.Sprintf("merging %s into %s", p.Branch, p.Base))
		if _, err := git(p.BaseDir, "merge", "--ff-only", p.Branch); err != nil {
			if now, e := revParse(p.BaseDir, p.Base); e == nil && now != before {
				if attempt >= tries {
					return p, fmt.Errorf("%s moved during each of %d attempts; try again when the fleet is quieter", p.Base, tries)
				}
				logf(fmt.Sprintf("%s moved before the merge; retrying (%d/%d)", p.Base, attempt+1, tries))
				continue
			}
			if _, err := gitEnv(p.BaseDir, []string{"GIT_EDITOR=true"}, "merge", "--no-ff", "--no-edit", p.Branch); err != nil {
				// Leave no half-merge behind: a MERGING base checkout
				// blocks every other agent's fleet merge.
				if _, e := git(p.BaseDir, "merge", "--abort"); e != nil {
					logx.For("worktree").Warn("merge --abort failed", "dir", p.BaseDir, "err", e)
				}
				return p, fmt.Errorf("merging %s into %s failed, merge aborted: %w", p.Branch, p.Base, err)
			}
		}
		if o.Check != nil {
			logf("checks on " + p.Base)
			if err := o.Check(p.BaseDir); err != nil {
				head, _ := revParse(p.BaseDir, p.Base)
				return p, fmt.Errorf("checks failed on %s after the merge: %w; %s now contains the merge at %s — fix forward, fleet does not reset your %s (ADR-29)%s",
					p.Base, err, p.Base, shortSHA(head), p.Base, dirtyNote(p.BaseDir))
			}
		}
		return p, nil
	}
}

// agentTrailerExec runs after each commit a fleet/<name> rebase replays: it
// adds `Fleet-Agent: <name>` (FLEET_AGENT) unless the commit names an agent
// already, so `fleet recall` can tell who made a fast-forwarded commit
// (ADR-137).
const agentTrailerExec = `test -n "$(git log -1 --format='%(trailers:key=Fleet-Agent,valueonly)')" || git commit -q --amend --allow-empty --no-edit --no-verify --trailer "Fleet-Agent: $FLEET_AGENT"`

func (o Options) appendOnly() map[string]bool {
	if o.AppendOnly == nil {
		return DefaultRepoConfig().AppendOnly
	}
	return o.AppendOnly
}

// rebase replays the branch onto the base, resolving conflicts in the
// append-only files as they come and aborting on any other.
func rebase(p *Plan, appendOnly map[string]bool, logf func(string)) error {
	// diff3 markers carry the replayed commit's base, which KeepBoth needs
	// to tell a line the commit removed (an old ADR number) from a new one.
	args, env := []string{"-c", "merge.conflictStyle=diff3", "rebase"}, []string{"GIT_EDITOR=true"}
	if name, ok := strings.CutPrefix(p.Branch, "fleet/"); ok {
		args = append(args, "--exec", agentTrailerExec)
		env = append(env, "FLEET_AGENT="+name)
	}
	_, err := gitEnv(p.Dir, env, append(args, p.Base)...)
	for i := 0; err != nil; i++ {
		if i > 100 {
			abortRebase(p.Dir)
			return fmt.Errorf("rebase made no progress after 100 conflicts")
		}
		unmerged, uerr := unmergedFiles(p.Dir)
		if uerr != nil || len(unmerged) == 0 {
			abortRebase(p.Dir)
			return fmt.Errorf("rebase onto %s failed: %w", p.Base, err)
		}
		var bad []string
		for _, f := range unmerged {
			if _, ok := appendOnly[path.Clean(f)]; !ok {
				bad = append(bad, f)
			}
		}
		if len(bad) > 0 {
			abortRebase(p.Dir)
			return &ConflictError{Files: bad, Worktrees: othersTouching(p, bad)}
		}
		for _, f := range unmerged {
			// Replaying our commit onto the base makes "theirs" our own
			// side; where it goes is the file's own order.
			theirsFirst := appendOnly[path.Clean(f)]
			if err := resolveFile(p.Dir, f, theirsFirst); err != nil {
				abortRebase(p.Dir)
				return err
			}
			if _, err := git(p.Dir, "add", "--", f); err != nil {
				abortRebase(p.Dir)
				return err
			}
		}
		logf("kept both sides in " + strings.Join(unmerged, ", "))
		_, err = gitEnv(p.Dir, env, "-c", "merge.conflictStyle=diff3", "rebase", "--continue")
	}
	return nil
}

func abortRebase(dir string) {
	if _, err := git(dir, "rebase", "--abort"); err != nil {
		logx.For("worktree").Warn("rebase --abort failed", "dir", dir, "err", err)
	}
}

func unmergedFiles(dir string) ([]string, error) {
	out, err := git(dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	var files []string
	for f := range strings.SplitSeq(out, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, nil
}

func dirtyFiles(dir string) ([]string, error) {
	out, err := git(dir, "status", "--porcelain", "-z", "--untracked-files=no")
	if err != nil {
		return nil, err
	}
	return ParseStatus(out), nil
}

// mergeWrites are the files merging the worktree's branch into base writes:
// those committed since the merge base, plus tracked uncommitted ones, which
// must be committed before the merge. Untracked files never reach base.
func mergeWrites(top, base string) ([]string, error) {
	out, err := git(top, "diff", "--name-only", "--no-renames", base+"...HEAD")
	if err != nil {
		return nil, err
	}
	files, err := dirtyFiles(top)
	if err != nil {
		return nil, err
	}
	for f := range strings.SplitSeq(out, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// dirtyOverlap returns the files in want that are uncommitted in dir,
// untracked ones included.
func dirtyOverlap(dir string, want []string) ([]string, error) {
	out, err := git(dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, f := range want {
		set[f] = true
	}
	var files []string
	for _, f := range ParseStatus(out) {
		if set[f] {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return slices.Compact(files), nil
}

// dirtyNote names the base checkout's uncommitted files, which a failed
// check there also saw; the same commit passed on the clean branch.
func dirtyNote(dir string) string {
	dirty, err := dirtyFiles(dir)
	if err != nil || len(dirty) == 0 {
		return ""
	}
	return fmt.Sprintf("; %s also has uncommitted changes the check saw: %s", dir, strings.Join(dirty, ", "))
}

func currentBranch(dir string) (string, error) {
	out, err := git(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("%s is not on a branch (detached HEAD)", dir)
	}
	return strings.TrimSpace(out), nil
}

// branchWorktree finds the checkout that has branch checked out.
func branchWorktree(dir, branch string) (string, error) {
	out, err := git(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	for _, w := range Parse(out) {
		if !w.Bare && !w.Prunable && w.Branch == branch {
			return realPath(w.Path), nil
		}
	}
	return "", fmt.Errorf("no worktree has %s checked out", branch)
}

func mergeBase(dir, a, b string) (string, error) {
	out, err := git(dir, "merge-base", a, b)
	return strings.TrimSpace(out), err
}

// ShortCommit is rev's commit in dir, shortened; "" when git can't name it.
func ShortCommit(dir, rev string) string {
	s, err := revParse(dir, rev)
	if err != nil {
		return "" // the merge event just goes without its commit
	}
	return shortSHA(s)
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func revParse(dir, rev string) (string, error) {
	out, err := git(dir, "rev-parse", "--verify", rev)
	return strings.TrimSpace(out), err
}

func aheadBehind(dir, base string) (ahead, behind int, err error) {
	out, err := git(dir, "rev-list", "--left-right", "--count", "HEAD..."+base)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("rev-list gave %q", out)
	}
	ahead, _ = strconv.Atoi(f[0])
	behind, _ = strconv.Atoi(f[1])
	return ahead, behind, nil
}

// contains reports whether the worktree at path has commit sha in its history.
func contains(wt, sha string) bool {
	_, err := git(wt, "merge-base", "--is-ancestor", sha, "HEAD")
	return err == nil
}

// gitEnv is git with extra environment, for the commands that would otherwise
// open an editor.
func gitEnv(dir string, env []string, args ...string) (string, error) {
	if err := guard(dir, args); err != nil {
		return "", err
	}
	cmd := gitCmd(context.Background(), dir, env, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

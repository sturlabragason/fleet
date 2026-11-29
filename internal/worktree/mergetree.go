package worktree

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Predict asks git merge-tree, in one process, which of the plan's
// overlapping files really conflict (ADR-223): with the base (Conflicts, the
// files the rebase would stop on) and with each neighbour. A neighbour whose
// overlap all merges clean is marked Clean and no longer orders the merge.
// When merge-tree can't answer, the plan keeps the file-overlap order and
// the failure is logged.
func (p *Plan) Predict(ctx context.Context, appendOnly map[string]bool) {
	if err := p.predict(ctx, appendOnly); err != nil {
		logx.For("worktree").Warn("merge-tree prediction failed; file overlap only", "err", err)
	}
}

func (p *Plan) predict(ctx context.Context, appendOnly map[string]bool) error {
	base, err := revParse(p.Dir, "refs/heads/"+p.Base)
	if err != nil {
		return err
	}
	head, ours, err := ourSide(ctx, p.Dir, p.Files)
	if err != nil {
		return err
	}
	// The first check is the rebase onto the base; with nothing new on the
	// base it can't conflict and has no files to ask about.
	var onBase []string
	if p.Behind > 0 {
		for f := range ours {
			onBase = append(onBase, f)
		}
	}
	checks := []overlapCheck{{head: base, files: onBase}}
	var idx []int
	for i, o := range p.Neighbours {
		if o.hasOurs {
			continue
		}
		c, err := newCheck(ctx, o.Path, o.head, o.Files, ours, appendOnly)
		if err != nil {
			return err
		}
		checks = append(checks, c)
		idx = append(idx, i)
	}
	vs, err := predict(ctx, p.Dir, head, ours, checks, appendOnly)
	if err != nil {
		return err
	}
	p.Predicted, p.Conflicts = true, sortStrings(vs[0].conflicts)
	for k, i := range idx {
		n, v := &p.Neighbours[i], vs[k+1]
		n.Conflicts = sortStrings(v.conflicts)
		if len(v.clean) == len(n.Files) {
			n.Clean, n.First, n.Why = true, false, "overlaps, merges clean (git merge-tree)"
		}
	}
	return nil
}

// ourSide is this worktree's commit and the files of changes it has
// committed (a file changed in both counts as uncommitted).
func ourSide(ctx context.Context, dir string, changes []string) (head string, ours map[string]bool, err error) {
	if head, err = revParse(dir, "HEAD"); err != nil {
		return "", nil, err
	}
	dirty, err := uncommitted(ctx, dir)
	if err != nil {
		return "", nil, err
	}
	ours = map[string]bool{}
	for _, f := range changes {
		if !dirty[f] {
			ours[f] = true
		}
	}
	return head, ours, nil
}

// newCheck is the check for the worktree at wt, reading its uncommitted
// files only when merge-tree has one to judge: not append-only, and
// committed on our side.
func newCheck(ctx context.Context, wt, head string, files []string, ours, appendOnly map[string]bool) (overlapCheck, error) {
	c := overlapCheck{head: head, files: files}
	for _, f := range files {
		if ours[f] && !isAppendOnly(appendOnly, f) {
			var err error
			if c.dirty, err = uncommitted(ctx, wt); err != nil {
				return c, fmt.Errorf("worktree %s: %w", wt, err)
			}
			break
		}
	}
	return c, nil
}

// conflictNote is the dry run's "; conflicts in ..." suffix, empty for none.
func conflictNote(files []string) string {
	if len(files) == 0 {
		return ""
	}
	return "; git merge-tree: conflicts in " + strings.Join(files, ", ")
}

func sortStrings(s []string) []string {
	sort.Strings(s)
	return s
}

// overlapCheck is one other side whose files overlap ours: its commit, the
// files both change, and which of them it has uncommitted (merge-tree sees
// only commits).
type overlapCheck struct {
	head  string
	files []string
	dirty map[string]bool
}

// verdict sorts one check's files: clean merge without a conflict (an
// append-only file, which the rebase resolver keeps both sides of, or a file
// committed on both sides that git merge-tree merges cleanly); conflicts are
// the ones merge-tree reports conflicted. The rest stays a plain overlap.
type verdict struct {
	clean, conflicts []string
}

// predict answers every check with one `git merge-tree --stdin` run in dir,
// merging head (our commit) with each check's head (ADR-223). ours are the
// files we have committed; a file either side has only uncommitted can't be
// judged and stays a plain overlap. A merge-tree failure (git older than
// 2.40, a bad commit) is an error and the caller keeps the overlap answer.
func predict(ctx context.Context, dir, head string, ours map[string]bool, checks []overlapCheck, appendOnly map[string]bool) ([]verdict, error) {
	out := make([]verdict, len(checks))
	cands := make([][]string, len(checks))
	var in strings.Builder
	var asked []int
	for i, c := range checks {
		for _, f := range c.files {
			switch {
			case isAppendOnly(appendOnly, f):
				out[i].clean = append(out[i].clean, f)
			// A path Changes got quoted (non-ASCII, core.quotePath) can't be
			// matched against merge-tree's raw names: leave it an overlap.
			case ours[f] && !c.dirty[f] && !strings.HasPrefix(f, `"`):
				cands[i] = append(cands[i], f)
			}
		}
		if len(cands[i]) > 0 {
			fmt.Fprintf(&in, "%s %s\n", head, c.head)
			asked = append(asked, i)
		}
	}
	if len(asked) == 0 {
		return out, nil
	}
	res, err := mergeTree(ctx, dir, in.String(), len(asked))
	if err != nil {
		return nil, err
	}
	for k, i := range asked {
		for _, f := range cands[i] {
			if res[k][f] {
				out[i].conflicts = append(out[i].conflicts, f)
			} else {
				out[i].clean = append(out[i].clean, f)
			}
		}
	}
	return out, nil
}

// mergeTree runs `git merge-tree --stdin --write-tree --name-only
// --no-messages` on in (one "<commit> <commit>" line per merge) and returns,
// per merge, its conflicted paths. Each merge prints
// "<status>\0<tree>\0<path>\0...\0" ending in an empty field.
func mergeTree(ctx context.Context, dir, in string, n int) ([]map[string]bool, error) {
	out, err := gitIn(ctx, dir, strings.NewReader(in), "merge-tree", "--stdin", "--write-tree", "--name-only", "--no-messages")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	var res []map[string]bool
	for i := 0; i+1 < len(fields) && len(res) < n; {
		status := fields[i]
		if status != "0" && status != "1" {
			return nil, fmt.Errorf("git merge-tree: unexpected status %q", status)
		}
		m := map[string]bool{}
		for i += 2; i < len(fields) && fields[i] != ""; i++ {
			m[fields[i]] = true
		}
		i++ // the empty field that ends this merge
		res = append(res, m)
	}
	if len(res) != n {
		return nil, fmt.Errorf("git merge-tree: %d of %d merges answered", len(res), n)
	}
	return res, nil
}

func isAppendOnly(appendOnly map[string]bool, f string) bool {
	_, ok := appendOnly[path.Clean(f)]
	return ok
}

// uncommitted is the set of a worktree's uncommitted files, untracked ones
// included, as Changes reads them.
func uncommitted(ctx context.Context, dir string) (map[string]bool, error) {
	out, err := gitCtx(ctx, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, f := range ParseStatus(out) {
		m[f] = true
	}
	return m, nil
}

package worktree

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Plan is the order `fleet merge` would take: this worktree's branch, the base
// it rebases onto, the checkout that holds the base, and every other worktree
// whose files overlap ours, each marked with whether it merges before us.
type Plan struct {
	Dir        string      `json:"dir"`
	Branch     string      `json:"branch"`
	Base       string      `json:"base"`
	BaseDir    string      `json:"base_dir"`
	Ahead      int         `json:"ahead"`
	Behind     int         `json:"behind"`
	Files      []string    `json:"files"`
	Neighbours []Neighbour `json:"neighbours"`
	// Predicted: git merge-tree checked the overlaps (Predict, ADR-223);
	// Conflicts are the files the rebase onto Base would stop on.
	Predicted bool     `json:"predicted,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	// BaseDirty are the base checkout's uncommitted files, untracked ones
	// included, that the branch also changes: the merge would overwrite
	// them, so it refuses. Other uncommitted files there don't matter.
	BaseDirty []string `json:"base_dirty,omitempty"`
	ignore    []string
}

// Neighbour is another worktree that changes some of the same files. Files is
// the overlap, not everything it changes.
type Neighbour struct {
	Path   string   `json:"path"`
	Branch string   `json:"branch"`
	Files  []string `json:"files"`
	First  bool     `json:"first"` // it merges before us
	Why    string   `json:"why"`
	// Clean: every overlapping file merges without a conflict, so no order
	// is needed; Conflicts are the ones git merge-tree says conflict (ADR-223).
	Clean     bool     `json:"clean,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	head      string
	hasOurs   bool // its branch already contains ours
}

// NewPlan reads the branch state `fleet merge` acts on. It fails when dir is
// not a feature worktree with its own branch and a base to merge into.
// ignore (absolute paths, e.g. agents' result files) is left out of every
// worktree's uncommitted changes, as in Changes.
func NewPlan(dir string, ignore ...string) (*Plan, error) {
	top, err := TopLevel(dir)
	if err != nil {
		return nil, err
	}
	branch, err := currentBranch(top)
	if err != nil {
		return nil, err
	}
	base := baseBranch(top)
	if base == "" {
		return nil, fmt.Errorf("no main or master branch to merge into")
	}
	if branch == base {
		return nil, fmt.Errorf("already on %s: run fleet merge from the feature worktree", base)
	}
	baseDir, err := branchWorktree(top, base)
	if err != nil {
		return nil, err
	}
	p := &Plan{Dir: top, Branch: branch, Base: base, BaseDir: baseDir, ignore: ignore}
	if p.Files, err = Changes(top, ignore...); err != nil {
		return nil, err
	}
	writes, err := mergeWrites(top, base)
	if err != nil {
		return nil, err
	}
	if p.BaseDirty, err = dirtyOverlap(baseDir, writes); err != nil {
		return nil, err
	}
	if p.Ahead, p.Behind, err = aheadBehind(top, base); err != nil {
		return nil, err
	}
	others, err := Others(top, ignore...)
	if err != nil {
		return nil, err
	}
	head, err := revParse(top, "HEAD")
	if err != nil {
		return nil, err
	}
	total := map[string]int{} // every file a worktree changes, not just the overlap
	for _, w := range others {
		total[w.Path] = len(w.Files)
	}
	for _, w := range Overlap(others, p.Files) {
		o := Neighbour{Path: w.Path, Branch: w.Branch, Files: w.Files, head: w.Head}
		switch {
		case p.Ahead > 0 && contains(w.Path, head):
			o.First, o.Why, o.hasOurs = true, "its branch already contains ours", true
		case total[w.Path] != len(p.Files):
			o.First = total[w.Path] < len(p.Files)
			o.Why = "fewer touched files merge first (cheaper rebase)"
		default:
			o.First = w.Branch < p.Branch
			o.Why = "same size: branch name breaks the tie"
		}
		p.Neighbours = append(p.Neighbours, o)
	}
	sort.Slice(p.Neighbours, func(i, j int) bool { return p.Neighbours[i].Path < p.Neighbours[j].Path })
	return p, nil
}

// Steps renders the plan as the ordered lines --dry-run prints.
func (p *Plan) Steps() []string {
	var s []string
	if len(p.BaseDirty) > 0 {
		s = append(s, "stop: "+p.baseDirtyMsg()+"; commit or stash them first")
	}
	for _, o := range p.Neighbours {
		if o.First {
			s = append(s, fmt.Sprintf("wait for %s (%s): %s — overlaps %s%s",
				o.Branch, o.Path, o.Why, strings.Join(o.Files, ", "), conflictNote(o.Conflicts)))
		}
	}
	for _, o := range p.Neighbours {
		if !o.First && !o.Clean {
			s = append(s, fmt.Sprintf("go before %s (%s): %s%s", o.Branch, o.Path, o.Why, conflictNote(o.Conflicts)))
		}
	}
	for _, o := range p.Neighbours {
		if o.Clean {
			s = append(s, fmt.Sprintf("no order with %s (%s): overlaps %s, merges clean",
				o.Branch, o.Path, strings.Join(o.Files, ", ")))
		}
	}
	s = append(s,
		fmt.Sprintf("rebase %s onto %s (%d ahead, %d behind)%s", p.Branch, p.Base, p.Ahead, p.Behind, conflictNote(p.Conflicts)),
		"run the checks on the rebased branch",
		fmt.Sprintf("merge %s into %s in %s (fast-forward when possible, else --no-ff)", p.Branch, p.Base, p.BaseDir),
		fmt.Sprintf("run the checks again on %s", p.Base))
	return s
}

// othersTouching names the other worktrees that change any of files.
func othersTouching(p *Plan, files []string) []string {
	ws, err := Others(p.Dir, p.ignore...)
	if err != nil {
		logx.For("worktree").Warn("other worktrees unreadable", "err", err)
		return nil
	}
	var names []string
	for _, w := range Overlap(ws, files) {
		names = append(names, w.Branch+" ("+w.Path+")")
	}
	sort.Strings(names)
	return names
}

func (p *Plan) baseDirtyMsg() string {
	return fmt.Sprintf("%s has uncommitted changes to %s, which %s also changes",
		p.BaseDir, strings.Join(p.BaseDirty, ", "), p.Branch)
}

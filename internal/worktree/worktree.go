// Package worktree lists the other git worktrees of a repo and the files each
// one changes, so an agent can check for overlap before editing
// (`fleet touching`, DESIGN §4). It runs git, the one external tool it needs.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Worktree is one entry of `git worktree list --porcelain`, plus the files it
// changes once Changes has run.
type Worktree struct {
	Path     string   `json:"path"`
	Branch   string   `json:"branch"` // short name; "(detached)" or "(bare)"
	Head     string   `json:"-"`
	Bare     bool     `json:"-"`
	Prunable bool     `json:"-"`
	Files    []string `json:"files"`
	Merged   bool     `json:"merged,omitempty"` // its work is in main (Merged); only `fleet touching --all` lists one with no tracked changes
	Clean    []string `json:"clean,omitempty"`  // of Files, the ones that merge with ours without a conflict (Touching, ADR-223)
}

// Parse reads `git worktree list --porcelain` output.
func Parse(out string) []Worktree {
	var ws []Worktree
	var cur *Worktree
	for line := range strings.SplitSeq(out, "\n") {
		key, val, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		if key == "worktree" {
			ws = append(ws, Worktree{Path: val})
			cur = &ws[len(ws)-1]
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "HEAD":
			cur.Head = val
		case "branch":
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Branch = "(detached)"
		case "bare":
			cur.Bare, cur.Branch = true, "(bare)"
		case "prunable":
			cur.Prunable = true
		}
	}
	return ws
}

// ParseStatus reads `git status --porcelain -z` output and returns the paths
// (for a rename or copy, both the new and the original path).
func ParseStatus(out string) []string {
	var files []string
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		e := parts[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if e[0] == 'R' || e[0] == 'C' { // with -z the original path follows
			if i+1 < len(parts) && parts[i+1] != "" {
				files = append(files, parts[i+1])
			}
			i++
		}
	}
	return files
}

// Overlap keeps, per worktree, only the files also in want, and drops
// worktrees with no overlap. The input is not modified.
func Overlap(ws []Worktree, want []string) []Worktree {
	set := map[string]bool{}
	for _, f := range want {
		set[filepath.ToSlash(filepath.Clean(f))] = true
	}
	var out []Worktree
	for _, w := range ws {
		var hit []string
		for _, f := range w.Files {
			if set[f] {
				hit = append(hit, f)
			}
		}
		if len(hit) > 0 {
			w.Files = hit
			out = append(out, w)
		}
	}
	return out
}

// RepoRel turns a file argument into a repo-relative path: an absolute path,
// or a path relative to cwd when that exists inside the repo, or else the
// argument itself taken as repo-relative.
func RepoRel(top, cwd, arg string) string {
	p := arg
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, arg)
		if _, err := os.Stat(p); err != nil {
			return filepath.ToSlash(filepath.Clean(arg))
		}
	}
	if r, err := filepath.Rel(realPath(top), realPath(p)); err == nil && filepath.IsLocal(r) {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(filepath.Clean(arg))
}

func git(dir string, args ...string) (string, error) {
	return gitCtx(context.Background(), dir, args...)
}

// gitCtx runs git in dir without inherited GIT_DIR-style variables (a git
// hook or wrapper may set them), which would point every dir at one repo.
func gitCtx(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitKeep(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return out, nil
}

// gitKeep is gitCtx that also returns stdout when git fails, for commands
// that report per item and exit non-zero when one fails (git push).
func gitKeep(ctx context.Context, dir string, args ...string) (string, error) {
	return gitIn(ctx, dir, nil, args...)
}

// gitIn is gitKeep with in as git's stdin.
func gitIn(ctx context.Context, dir string, in io.Reader, args ...string) (string, error) {
	return gitInEnv(ctx, dir, in, nil, args...)
}

// gitCmd is git in dir without inherited GIT_DIR-style variables, plus env.
func gitCmd(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	for _, e := range os.Environ() {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE":
		default:
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

// gitInEnv is gitIn with env added to git's environment.
func gitInEnv(ctx context.Context, dir string, in io.Reader, env []string, args ...string) (string, error) {
	if err := guard(dir, args); err != nil {
		return "", err
	}
	cmd := gitCmd(ctx, dir, env, args...)
	cmd.Stdin = in
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return string(out), fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// TopLevel returns the root of the worktree that contains dir.
func TopLevel(dir string) (string, error) { return topLevel(context.Background(), dir) }

func topLevel(ctx context.Context, dir string) (string, error) {
	out, err := gitCtx(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repo", dir)
	}
	return realPath(strings.TrimSpace(out)), nil
}

// CommonDir returns the git dir shared by every worktree of the repo that
// contains dir, so two dirs in worktrees of one repo give the same path.
// It gives up after 2s: the mail access check calls it under mail.lock.
func CommonDir(dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := gitCtx(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repo", dir)
	}
	return realPath(strings.TrimSpace(out)), nil
}

// Others lists every worktree of the repo containing dir except the one dir
// is in, with the files each changes, skipping bare, prunable and unchanged
// worktrees. It fails closed: if any worktree's changes can't be read, it
// returns an error rather than a list that might wrongly look clear. ignore
// is passed on to Changes.
func Others(dir string, ignore ...string) ([]Worktree, error) {
	ws, _, err := others(context.Background(), dir, true, ignore...)
	return ws, err
}

// others is Others; with all false it leaves out the worktrees whose work is
// in main (Merged) and whose only uncommitted changes are result files
// and counts them in left (ADR-132). Each worktree is read concurrently.
func others(ctx context.Context, dir string, all bool, ignore ...string) (res []Worktree, left int, err error) {
	top, err := topLevel(ctx, dir)
	if err != nil {
		return nil, 0, err
	}
	out, err := gitCtx(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, 0, err
	}
	var ws []Worktree
	for _, w := range Parse(out) {
		if !w.Bare && !w.Prunable && realPath(w.Path) != top {
			ws = append(ws, w)
		}
	}
	heads := make([]string, len(ws))
	for i, w := range ws {
		heads[i] = w.Head
	}
	merged := mergedAll(ctx, dir, heads)
	skip := make([]bool, len(ws))
	errs := make([]error, len(ws))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range ws {
		wg.Add(1)
		go func(w *Worktree, i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if w.Merged = merged[i]; w.Merged && !all && onlyResults(ctx, w.Path, ignore) {
				skip[i] = true
				return
			}
			w.Files, errs[i] = changes(ctx, w.Path, ignore...)
		}(&ws[i], i)
	}
	wg.Wait()
	for i, w := range ws {
		if errs[i] != nil {
			logx.For("worktree").Warn("changes unreadable", "worktree", w.Path, "err", errs[i])
			return nil, 0, fmt.Errorf("worktree %s: %w", w.Path, errs[i])
		}
		if skip[i] {
			left++
		} else if len(w.Files) > 0 {
			res = append(res, w)
		}
	}
	return res, left, nil
}

// onlyResults reports whether wt's uncommitted changes are at most untracked
// result files: those in ignore or a `result*.md` at its root. A new file an
// agent has not staged yet still counts, so a merged worktree at main's HEAD
// with fresh work is never left out of `fleet touching`.
func onlyResults(ctx context.Context, wt string, ignore []string) bool {
	out, err := gitCtx(ctx, wt, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return false
	}
	var skip map[string]bool
	for r := range strings.SplitSeq(out, "\x00") {
		if r == "" {
			continue
		}
		if !strings.HasPrefix(r, "?? ") {
			return false
		}
		f := r[3:]
		if root, _ := filepath.Match("result*.md", f); root {
			continue
		}
		if skip == nil {
			skip = Ignored(wt, ignore)
		}
		if !skip[f] {
			return false
		}
	}
	return true
}

// Changes returns the repo-relative files a worktree changes: those differing
// from its merge base with main (or master; skipped if neither exists) plus
// uncommitted ones, including untracked. Renames count as both paths. Any git
// failure is an error, so a caller never mistakes it for "no changes".
// ignore holds absolute paths, such as agents' task-card result files (#11),
// left out of the uncommitted part; a committed change to one still counts,
// since it would conflict on merge.
func Changes(wt string, ignore ...string) ([]string, error) {
	return changes(context.Background(), wt, ignore...)
}

func changes(ctx context.Context, wt string, ignore ...string) ([]string, error) {
	set := map[string]bool{}
	if base := baseBranchCtx(ctx, wt); base != "" {
		mb, err := gitCtx(ctx, wt, "merge-base", "HEAD", base)
		if err != nil {
			return nil, err
		}
		out, err := gitCtx(ctx, wt, "diff", "--name-only", "--no-renames", strings.TrimSpace(mb))
		if err != nil {
			return nil, err
		}
		for f := range strings.SplitSeq(out, "\n") {
			if f = strings.TrimSpace(f); f != "" {
				set[f] = true
			}
		}
	}
	out, err := gitCtx(ctx, wt, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	skip := Ignored(wt, ignore)
	for _, f := range ParseStatus(out) {
		if !skip[f] {
			set[f] = true
		}
	}
	files := make([]string, 0, len(set))
	for f := range set {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

// ChangedSince is which of files (repo-relative) differ from commit rev in the
// work tree holding dir, uncommitted edits included, sorted. A renamed file
// counts under its old path.
func ChangedSince(ctx context.Context, dir, rev string, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil // no pathspec would mean every file
	}
	top, err := topLevel(ctx, dir)
	if err != nil {
		return nil, err
	}
	// Literal pathspecs: a path may hold glob characters (app/[id]/page.tsx).
	cmd := gitCmd(ctx, top, []string{"GIT_LITERAL_PATHSPECS=1", "GIT_OPTIONAL_LOCKS=0"},
		append([]string{"diff", "--name-only", "--no-renames", "-z", rev, "--"}, files...)...)
	cmd.WaitDelay = time.Second // a clean filter (git-lfs) can outlive a killed git and hold its pipes
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff %.8s: %w", rev, err)
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

// Ignored maps the absolute paths in ignore that lie inside the work tree
// holding dir to their repo-relative form, as git status prints them.
func Ignored(dir string, ignore []string) map[string]bool {
	if len(ignore) == 0 {
		return nil
	}
	top, err := TopLevel(dir)
	if err != nil {
		return nil
	}
	m := map[string]bool{}
	for _, p := range ignore {
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		// The file may not exist: resolve its directory, keep its name.
		full := filepath.Join(realPath(filepath.Dir(p)), filepath.Base(p))
		if r, err := filepath.Rel(top, full); err == nil && r != "." && filepath.IsLocal(r) {
			m[filepath.ToSlash(r)] = true
		}
	}
	return m
}

// baseBranch returns "main", else "master", else "".
func baseBranch(wt string) string { return baseBranchCtx(context.Background(), wt) }

func baseBranchCtx(ctx context.Context, wt string) string {
	for _, b := range []string{"main", "master"} {
		if _, err := gitCtx(ctx, wt, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b
		}
	}
	return ""
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

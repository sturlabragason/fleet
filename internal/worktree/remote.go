package worktree

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Remote is the remote fleet pushes agent branches to for CI (ADR-69).
const Remote = "origin"

// remoteTimeout bounds one network git call (fetch, push) on a branch sweep.
const remoteTimeout = 20 * time.Second

// BaseTip is the repo's base branch (main or master) and its local head.
func BaseTip(dir string) (base, tip string, err error) {
	if base = baseBranch(dir); base == "" {
		return "", "", fmt.Errorf("%s: no main or master branch", dir)
	}
	tip, err = revParse(dir, base)
	return base, tip, err
}

// PushBase pushes rev to base on Remote as a fast-forward: never forced, and
// the repo's pre-push hook runs (ADR-276).
func PushBase(ctx context.Context, dir, base, rev string) error {
	_, err := gitCtx(ctx, dir, "push", "--quiet", Remote, rev+":refs/heads/"+base)
	return err
}

// RemoteBranch is one fleet/ branch on the remote (`fleet branches`, ADR-87).
type RemoteBranch struct {
	Branch   string `json:"branch"` // fleet/<name>, without the remote
	Sha      string `json:"sha"`
	Merged   bool   `json:"merged"` // every commit is in main, by ancestry or by patch
	Agent    string `json:"agent"`  // "live", "parked", "closed" or ""
	Prunable bool   `json:"prunable"`
}

// RemoteBranches fetches the remote with --prune and lists its fleet/
// branches. agents maps a branch to the board state ("live" or "parked") of
// the agent on it; those are never prunable.
func RemoteBranches(main string, agents map[string]string) ([]RemoteBranch, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	_, err := gitCtx(ctx, main, "fetch", "--quiet", "--prune", Remote)
	cancel()
	if err != nil {
		return nil, err
	}
	out, err := git(main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes/"+Remote+"/"+BranchPrefix)
	if err != nil {
		return nil, err
	}
	var bs []RemoteBranch
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		ref, sha, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		b := RemoteBranch{Branch: strings.TrimPrefix(ref, "refs/remotes/"+Remote+"/"), Sha: sha}
		b.Agent = agents[b.Branch]
		bs = append(bs, b)
	}
	shas := make([]string, len(bs))
	for i, b := range bs {
		shas[i] = b.Sha
	}
	for i, m := range MergedAll(main, shas) {
		bs[i].Merged, bs[i].Prunable = m, m && bs[i].Agent == ""
	}
	return bs, nil
}

// PruneRemote deletes the prunable branches from the remote in one push.
// Each delete carries a lease on the sha that was checked, so a branch that
// moved since is refused, not lost. It returns the branches deleted.
func PruneRemote(main string, bs []RemoteBranch) ([]string, error) {
	args := []string{"push", "--porcelain", Remote}
	var specs, names []string
	for _, b := range bs {
		if !b.Prunable {
			continue
		}
		args = append(args, "--force-with-lease=refs/heads/"+b.Branch+":"+b.Sha)
		specs = append(specs, ":refs/heads/"+b.Branch)
		names = append(names, b.Branch)
	}
	if len(specs) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	out, err := gitKeep(ctx, main, append(args, specs...)...)
	// --porcelain reports each ref; with a refused lease git still deletes
	// the others and exits non-zero, so read what happened per ref.
	var done []string
	for _, n := range names {
		if strings.Contains(out, "-\t:refs/heads/"+n+"\t[deleted]") {
			done = append(done, n)
		}
	}
	if err != nil && len(done) < len(names) {
		return done, fmt.Errorf("%d of %d not deleted: %w", len(names)-len(done), len(names), err)
	}
	return done, nil
}

// DeleteMergedRemote deletes branch from the remote when it is merged into
// main (Merged) and was pushed: the closing agent's safety net (ADR-87). A
// branch with no remote-tracking ref was never pushed from here and costs no
// network call. It reports whether the branch was deleted.
func DeleteMergedRemote(dir, branch string) (bool, error) {
	if !strings.HasPrefix(branch, BranchPrefix) {
		return false, nil
	}
	tracking := "refs/remotes/" + Remote + "/" + branch
	if _, err := git(dir, "rev-parse", "--verify", "--quiet", tracking); err != nil {
		return false, nil //nolint:nilerr // no tracking ref means nothing on the remote to delete
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	_, err := gitCtx(ctx, dir, "fetch", "--quiet", Remote, "+refs/heads/"+branch+":"+tracking)
	cancel()
	if err != nil {
		// Gone from the remote already (a GitHub auto-delete, a sweep):
		// drop the stale tracking ref and stop.
		ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
		out, lerr := gitCtx(ctx, dir, "ls-remote", "--heads", Remote, "refs/heads/"+branch)
		cancel()
		if lerr == nil && strings.TrimSpace(out) == "" {
			_, _ = git(dir, "update-ref", "-d", tracking) // left behind, the next sweep drops it
			return false, nil
		}
		return false, err
	}
	sha, err := git(dir, "rev-parse", tracking)
	if err != nil {
		return false, err
	}
	b := RemoteBranch{Branch: branch, Sha: strings.TrimSpace(sha), Prunable: true}
	if b.Merged = Merged(dir, b.Sha); !b.Merged {
		return false, nil
	}
	done, err := PruneRemote(dir, []RemoteBranch{b})
	return len(done) == 1, err
}

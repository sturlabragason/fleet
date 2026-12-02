package worktree

// Turn checkpoints (ADR-252): a commit of a worktree's whole state, tracked,
// staged, unstaged and untracked files but not ignored ones, made through a
// temporary index so the agent's index, HEAD and files are never touched.
// They live on hidden refs, refs/fleet/ckpt/<agent>/<n>, that no branch,
// push or log shows.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CheckpointKeep is how many checkpoints an agent keeps; older ones are
// pruned when a new one is made.
const CheckpointKeep = 20

const ckptRefs = "refs/fleet/ckpt/"

// ckptMu keeps one process from numbering two checkpoints at once; between
// processes update-ref's create-only check does.
var ckptMu sync.Mutex

// Checkpoint is one saved worktree state of an agent.
type Checkpoint struct {
	N      int       `json:"n"`
	Commit string    `json:"commit"`
	Tree   string    `json:"-"`
	Time   time.Time `json:"time"`
}

// ErrNoCheckpoint is Rollback's error when the checkpoint asked for is not
// there.
var ErrNoCheckpoint = errors.New("no such checkpoint")

// ckptIdent names fleet as the author, so a repo without user.name works.
var ckptIdent = []string{
	"GIT_AUTHOR_NAME=fleet", "GIT_AUTHOR_EMAIL=fleet@localhost",
	"GIT_COMMITTER_NAME=fleet", "GIT_COMMITTER_EMAIL=fleet@localhost",
}

// Snapshot saves the worktree at dir as agent's next checkpoint. made is
// false when the files are the same as the last checkpoint's, which it
// returns instead.
func Snapshot(ctx context.Context, dir, agent string) (c Checkpoint, made bool, err error) {
	ckptMu.Lock()
	defer ckptMu.Unlock()
	top, err := topLevel(ctx, dir)
	if err != nil {
		return c, false, err
	}
	tree, err := worktreeTree(ctx, top)
	if err != nil {
		return c, false, err
	}
	have, err := Checkpoints(ctx, top, agent)
	if err != nil {
		return c, false, err
	}
	if len(have) > 0 && have[len(have)-1].Tree == tree {
		return have[len(have)-1], false, nil
	}
	argv := []string{"commit-tree", tree}
	if head, err := gitCtx(ctx, top, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err == nil {
		argv = append(argv, "-p", strings.TrimSpace(head))
	}
	n := 1
	if len(have) > 0 {
		n = have[len(have)-1].N + 1
	}
	argv = append(argv, "-m", fmt.Sprintf("fleet checkpoint %s %d", agent, n))
	out, err := gitInEnv(ctx, top, nil, ckptIdent, argv...)
	if err != nil {
		return c, false, fmt.Errorf("checkpoint commit: %w", err)
	}
	c = Checkpoint{Commit: strings.TrimSpace(out), Tree: tree, Time: time.Now()}
	// Another process may take n first: the empty old value makes
	// update-ref create the ref only, so try the next number.
	for try := 0; ; try++ {
		c.N = n + try
		_, err = gitCtx(ctx, top, "update-ref", "-m", "fleet checkpoint", ckptRef(agent, c.N), c.Commit, "")
		if err == nil || try == 4 {
			break
		}
	}
	if err != nil {
		return c, false, fmt.Errorf("checkpoint ref: %w", err)
	}
	return c, true, pruneCheckpoints(ctx, top, agent)
}

// worktreeTree writes the tree of every file in the worktree at top that git
// doesn't ignore, through a copy of its index.
func worktreeTree(ctx context.Context, top string) (string, error) {
	tmp, err := os.MkdirTemp("", "fleet-ckpt-")
	if err != nil {
		return "", fmt.Errorf("checkpoint index: %w", err)
	}
	defer os.RemoveAll(tmp)
	idx := filepath.Join(tmp, "index")
	// The copy keeps the index's stat cache, so add doesn't hash every file,
	// and its mtime, so git's racy-entry check still re-hashes a file
	// rewritten at the same size in the second its entry was written.
	if src, err := gitCtx(ctx, top, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		if err := copyFile(strings.TrimSpace(src), idx); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("checkpoint index: %w", err)
		}
	}
	env := []string{"GIT_INDEX_FILE=" + idx}
	if _, err := gitInEnv(ctx, top, nil, env, "add", "-A", "--", ":/"); err != nil {
		return "", fmt.Errorf("checkpoint add: %w", err)
	}
	out, err := gitInEnv(ctx, top, nil, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("checkpoint tree: %w", err)
	}
	return strings.TrimSpace(out), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close() //nolint:gosec // the copy error is the one to report
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}

func ckptRef(agent string, n int) string { return ckptRefs + agent + "/" + strconv.Itoa(n) }

// Checkpoints lists agent's checkpoints in the repo of dir, oldest first.
func Checkpoints(ctx context.Context, dir, agent string) ([]Checkpoint, error) {
	out, err := gitCtx(ctx, dir, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(tree)%00%(committerdate:unix)", ckptRefs+agent+"/")
	if err != nil {
		return nil, fmt.Errorf("list checkpoints: %w", err)
	}
	var cs []Checkpoint
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\x00")
		if len(f) != 4 {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(f[0], ckptRefs+agent+"/"))
		if err != nil {
			continue // not one of ours
		}
		sec, _ := strconv.ParseInt(f[3], 10, 64)
		cs = append(cs, Checkpoint{N: n, Commit: f[1], Tree: f[2], Time: time.Unix(sec, 0)})
	}
	slices.SortFunc(cs, func(a, b Checkpoint) int { return a.N - b.N })
	return cs, nil
}

func pruneCheckpoints(ctx context.Context, dir, agent string) error {
	cs, err := Checkpoints(ctx, dir, agent)
	if err != nil || len(cs) <= CheckpointKeep {
		return err
	}
	var del strings.Builder
	for _, c := range cs[:len(cs)-CheckpointKeep] {
		fmt.Fprintf(&del, "delete %s\n", ckptRef(agent, c.N))
	}
	if _, err := gitIn(ctx, dir, strings.NewReader(del.String()), "update-ref", "--stdin"); err != nil {
		return fmt.Errorf("prune checkpoints: %w", err)
	}
	return nil
}

// previous is the index in cs of the state before saved: the newest older
// checkpoint with other files than the newest earlier copy of saved's, so a
// second default rollback steps back again instead of undoing the first.
func previous(cs []Checkpoint, saved Checkpoint) int {
	pos := slices.IndexFunc(cs, func(c Checkpoint) bool { return c.N == saved.N })
	for j := pos - 1; j >= 0; j-- {
		if cs[j].Tree == saved.Tree {
			pos = j
			break
		}
	}
	for j := pos - 1; j >= 0; j-- {
		if cs[j].Tree != saved.Tree {
			return j
		}
	}
	return -1
}

// Rollback puts the worktree at dir back to agent's checkpoint n, or with n
// 0 to the one before its current state (previous). It first saves the current state as
// a checkpoint (saved), so a rollback is undone by rolling back to saved.N.
// HEAD stays where it is; the index is reset to HEAD, so the checkpoint's
// changes show as uncommitted ones and its untracked files as untracked.
// Untracked files the checkpoint doesn't have are removed; ignored files stay.
func Rollback(ctx context.Context, dir, agent string, n int) (saved, to Checkpoint, err error) {
	saved, _, err = Snapshot(ctx, dir, agent)
	if err != nil {
		return saved, to, fmt.Errorf("save current state: %w", err)
	}
	cs, err := Checkpoints(ctx, dir, agent)
	if err != nil {
		return saved, to, err
	}
	i := slices.IndexFunc(cs, func(c Checkpoint) bool { return c.N == n })
	if n == 0 {
		i = previous(cs, saved)
	}
	if i < 0 {
		if n == 0 {
			return saved, to, fmt.Errorf("%w: %s has no checkpoint before %d", ErrNoCheckpoint, agent, saved.N)
		}
		return saved, to, fmt.Errorf("%w: %s has no checkpoint %d", ErrNoCheckpoint, agent, n)
	}
	to = cs[i]
	if to.Tree == saved.Tree {
		return saved, to, nil
	}
	top, err := topLevel(ctx, dir)
	if err != nil {
		return saved, to, err
	}
	steps := [][]string{
		{"restore", "--source=" + to.Commit, "--staged", "--worktree", "--", ":/"},
		{"clean", "-fdq", "--", ":/"},
		{"restore", "--staged", "--", ":/"},
	}
	for _, s := range steps {
		if _, err := gitCtx(ctx, top, s...); err != nil {
			return saved, to, fmt.Errorf("rollback (undo: fleet rollback %s %d): %w", agent, saved.N, err)
		}
	}
	return saved, to, nil
}

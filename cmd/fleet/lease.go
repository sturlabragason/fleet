package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/lease"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// leaseNow is the clock the lease commands read; tests move it.
var leaseNow = time.Now

// leaseSubs are `fleet lease` subcommands; any other first word is a file.
var leaseSubs = map[string]func(ctx context.Context, args []string) error{
	"release": leaseRelease,
	"ls":      leaseList,
	"check":   leaseCheck,
}

// cmdLease is `fleet lease` (ADR-348): declare files this worktree is about
// to edit, list or release them, and the pre-commit check that refuses a
// commit touching another worktree's leased file. Off unless [leases]
// enabled = true; `check` then passes silently so a hook can stay installed.
func cmdLease(args []string) error {
	ctx := context.Background()
	if len(args) > 0 {
		if h := leaseSubs[args[0]]; h != nil {
			return h(ctx, args[1:])
		}
	}
	return leaseTake(ctx, args)
}

func leasesOn() error {
	l, err := prefs.LoadLeases()
	if err != nil {
		return err
	}
	if !l.Enabled {
		return fmt.Errorf("leases are off: set enabled = true under [leases] in %s", prefs.Path())
	}
	return nil
}

// leaseRepo is the repo identity (git common dir) and worktree top of dir.
func leaseRepo(ctx context.Context, dir string) (repo, top string, err error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel").Output()
	if err != nil {
		return "", "", fmt.Errorf("%s is not in a git worktree: %w", dir, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return "", "", fmt.Errorf("git rev-parse in %s: unexpected output %q", dir, out)
	}
	return filepath.Clean(lines[0]), filepath.Clean(lines[1]), nil
}

// leasePaths turns file arguments, relative to the current dir or to the
// repo as `fleet touching` takes them, into paths relative to the worktree
// top, slash-separated.
func leasePaths(top string, files []string) ([]string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("current dir: %w", err)
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		rel := worktree.RepoRel(top, cwd, f)
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return nil, fmt.Errorf("%s is outside the worktree %s", f, top)
		}
		out = append(out, rel)
	}
	return out, nil
}

// leaseHolder names this worktree's agent for people: the pane's agent, else
// the worktree's dir name.
func leaseHolder(top string) string {
	if a := currentAgent(); a != "" {
		return a
	}
	return filepath.Base(top)
}

func leaseTake(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lease", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	ttl := fs.Duration("ttl", time.Hour, "how long the lease holds")
	files, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(files) == 0 || *ttl <= 0 {
		return errors.New("usage: fleet lease [-C dir] [--ttl 1h] <file>... (ttl above 0)")
	}
	if err := leasesOn(); err != nil {
		return err
	}
	repo, top, err := leaseRepo(ctx, *dir)
	if err != nil {
		return err
	}
	paths, err := leasePaths(top, files)
	if err != nil {
		return err
	}
	now := leaseNow()
	if err := lease.NewStore(logx.Home()).Take(repo, top, leaseHolder(top), paths, *ttl, now); err != nil {
		return err
	}
	fmt.Printf("leased %s until %s\n", strings.Join(paths, ", "), now.Add(*ttl).Local().Format("15:04"))
	return nil
}

func leaseRelease(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lease release", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	files, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	repo, top, err := leaseRepo(ctx, *dir)
	if err != nil {
		return err
	}
	paths, err := leasePaths(top, files)
	if err != nil {
		return err
	}
	n, err := lease.NewStore(logx.Home()).Release(repo, top, paths, leaseNow())
	if err != nil {
		return err
	}
	fmt.Printf("released %d lease(s)\n", n)
	return nil
}

func leaseList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lease ls", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repo, _, err := leaseRepo(ctx, *dir)
	if err != nil {
		return err
	}
	ls, err := lease.NewStore(logx.Home()).List(repo, leaseNow())
	if err != nil {
		return err
	}
	if *asJSON {
		if ls == nil {
			ls = []lease.Lease{}
		}
		return printJSON(os.Stdout, ls)
	}
	fmt.Print(leaseText(ls))
	return nil
}

func leaseText(ls []lease.Lease) string {
	var b strings.Builder
	for _, l := range ls {
		who := l.Holder
		if who == "" {
			who = l.Worktree
		}
		fmt.Fprintf(&b, "  %s  leased by %s until %s\n", l.Path, who, l.Until.Local().Format("15:04"))
	}
	return b.String()
}

// leaseCheck is the pre-commit check: the staged files another worktree
// holds a live lease on. guard = "refuse" (default) exits 1, "warn" prints
// and passes. Leases off: passes silently.
func leaseCheck(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lease check", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := prefs.LoadLeases()
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		return nil
	}
	repo, top, err := leaseRepo(ctx, *dir)
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "git", "-C", top, "diff", "--cached", "--name-only", "--no-renames", "-z").Output()
	if err != nil {
		return fmt.Errorf("staged files: %w", err)
	}
	staged := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	now := leaseNow()
	all, err := lease.NewStore(logx.Home()).List(repo, now)
	if err != nil {
		return err
	}
	held := lease.Conflicts(all, repo, top, staged, now)
	if len(held) == 0 {
		return nil
	}
	if cfg.Warn {
		fmt.Fprintln(os.Stderr, "fleet lease: warning: this commit touches leased files: "+lease.Describe(held))
		return nil
	}
	fmt.Fprintln(os.Stderr, "fleet lease: commit refused, leased by another worktree: "+lease.Describe(held)+
		"\n  wait for the lease to expire, ask its holder, or set guard = \"warn\" under [leases]")
	return exitCode(1)
}

// touchingLeases is the lease part of `fleet touching` (ADR-348): the live
// leases other worktrees of dir's repo hold, only those on files when files
// are given. Leases off, or dir not in a repo: none.
func touchingLeases(ctx context.Context, dir string, files []string) ([]lease.Lease, error) {
	if cfg, err := prefs.LoadLeases(); err != nil || !cfg.Enabled {
		return nil, err
	}
	repo, top, err := leaseRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	all, err := lease.NewStore(logx.Home()).List(repo, leaseNow())
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		var out []lease.Lease
		for _, l := range all {
			if l.Worktree != top {
				out = append(out, l)
			}
		}
		return out, nil
	}
	paths, err := leasePaths(top, files)
	if err != nil {
		return nil, err
	}
	return lease.Conflicts(all, repo, top, paths, leaseNow()), nil
}

// Package rmguard is fleet's backstop against an agent deleting what is not
// its own (ADR-334). Every agent's PATH starts with the guard dir (ADR-200);
// an rm shim there sends a recursive rm through `fleet rm-guard`, which sees
// the paths after the shell expanded them. It holds on every profile, for
// subagents and for the scripts agents run, whatever hooks the tool has.
//
// A recursive rm may reach the agent's own dir (DirEnv, set at spawn) and one
// child of a temp root (its own mktemp -d). Two or more children of temp roots
// in one call is what a glob like ~/.cache/tmp/tmp.* expands to, so it is
// refused, as is /, the home dir or a temp root itself. With no DirEnv (a
// process fleet did not spawn, or one spawned before this guard) only the
// temp-root and home rules apply.
package rmguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DirEnv names the agent's own dir in its environment.
const DirEnv = "FLEET_AGENT_DIR"

// Shim is the file name the guard installs.
const Shim = "rm"

// Install writes the rm shim into dir. Only a call with a recursive flag
// before `--` runs exe; the rest exec realRm directly, so plain rm stays cheap.
func Install(dir, exe, realRm string) error {
	if realRm == "" {
		return errors.New("rm guard: no rm on PATH")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("rm guard dir: %w", err)
	}
	body := "#!/bin/sh\n# fleet rm guard (ADR-334): recursive deletes go through fleet rm-guard.\n" +
		"g() { [ -x " + q(exe) + " ] && exec " + q(exe) + " rm-guard \"$@\"; }\n" +
		"for a; do case $a in --) break ;; --recursive) g \"$@\" ;; --*) ;; -*[rR]*) g \"$@\" ;; esac; done\n" +
		"exec " + q(realRm) + " \"$@\"\n"
	p := filepath.Join(dir, Shim)
	if b, err := os.ReadFile(p); err == nil && string(b) == body {
		return nil
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		return fmt.Errorf("rm guard shim: %w", err)
	}
	return nil
}

func q(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Real is the first rm on path outside the guard dir skip.
func Real(path, skip string) string {
	for _, d := range filepath.SplitList(path) {
		if d == "" || filepath.Clean(d) == filepath.Clean(skip) {
			continue
		}
		p := filepath.Join(d, Shim)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// TempRoots are the shared temp roots: /tmp, $TMPDIR and ~/.cache/tmp,
// each also as its resolved path.
func TempRoots(home, tmpdir string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range []string{"/tmp", tmpdir, filepath.Join(home, ".cache", "tmp")} {
		if p == "" {
			continue
		}
		ps := []string{filepath.Clean(p)}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			ps = append(ps, r)
		}
		for _, x := range ps {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	return out
}

// Check returns why rm args may not run from cwd, or nil.
func Check(args []string, cwd, agentDir, home string, roots []string) error {
	var targets []string
	recursive, opts := false, true
	for _, a := range args {
		switch {
		case opts && a == "--":
			opts = false
		case opts && a == "--recursive":
			recursive = true
		case opts && strings.HasPrefix(a, "--"):
		case opts && strings.HasPrefix(a, "-") && len(a) > 1:
			recursive = recursive || strings.ContainsAny(a, "rR")
		default:
			targets = append(targets, a)
		}
	}
	if !recursive {
		return nil
	}
	children := map[string]bool{}
	for _, t := range targets {
		if !filepath.IsAbs(t) {
			t = filepath.Join(cwd, t)
		}
		t = filepath.Clean(t)
		if t == "/" || t == filepath.Clean(home) {
			return fmt.Errorf("%s is / or the home dir", t)
		}
		root, child := underRoot(t, roots)
		if root != "" && child == "" {
			return fmt.Errorf("%s is a shared temp root", t)
		}
		if child != "" {
			children[root+"/"+child] = true
			continue
		}
		if agentDir != "" && !within(t, filepath.Clean(agentDir)) && !within(t, gitRoot(cwd)) {
			return fmt.Errorf("%s is outside this agent's dir %s and the repo it works in", t, agentDir)
		}
	}
	// Two named mktemp dirs (a trap cleaning up "$a" "$b") pass; a glob over
	// shared scratch expands to many.
	if len(children) > 2 {
		return fmt.Errorf("%d temp dirs in one call: a glob over shared scratch takes other agents' mktemp dirs", len(children))
	}
	return nil
}

// underRoot returns the temp root t sits in and t's first path element below
// it; root is "" when t is in none, child is "" when t is the root.
// The longest root wins, so a $TMPDIR inside /tmp counts as its own root.
func underRoot(t string, roots []string) (root, child string) {
	roots = slices.Clone(roots)
	slices.SortFunc(roots, func(a, b string) int { return len(b) - len(a) })
	for _, r := range roots {
		if t == r {
			return r, ""
		}
		if rest, ok := strings.CutPrefix(t, r+"/"); ok {
			c, _, _ := strings.Cut(rest, "/")
			return r, c
		}
	}
	return "", ""
}

func within(t, dir string) bool {
	return dir != "" && (t == dir || strings.HasPrefix(t, dir+"/"))
}

// gitRoot returns the nearest dir at or above cwd holding .git, or "" for
// none, the home dir's own repo included only when cwd is inside it.
func gitRoot(cwd string) string {
	for d := filepath.Clean(cwd); d != "/" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
	}
	return ""
}

package trust

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Hook is one executable git hook a command would run (ADR-257).
type Hook struct {
	Name   string // git's name for it: pre-push, post-receive, …
	Path   string // the file, absolute
	Remote bool   // it runs in the receiving repo, a local-path remote
}

// localPushHooks run in the pushing repo; --no-verify skips only pre-push.
// remotePushHooks run in the receiving repo, which is on this machine when
// the remote is a path.
var (
	localPushHooks  = []string{"pre-push", "reference-transaction"}
	remotePushHooks = []string{"pre-receive", "update", "proc-receive", "reference-transaction",
		"push-to-checkout", "post-receive", "post-update"}
)

// PushHooks lists the executable git hooks that each `git push` in the shell
// command would run when started in dir: the pushing repo's pre-push and
// reference-transaction from its hooks dir (core.hooksPath honoured), and the
// receive-side hooks of a remote that is a local path. It follows `cd X`,
// `pushd X`, `git -C X`, `--git-dir`, `--work-tree` and `-c core.hooksPath=`
// within the command. nil when the command pushes nothing or no hook file is
// executable.
func PushHooks(ctx context.Context, dir, command string) []Hook {
	var out []Hook
	for _, seg := range shellSegments(command) {
		if len(seg) == 2 && (seg[0] == "cd" || seg[0] == "pushd") {
			dir = pathArg(dir, seg[1])
			continue
		}
		p, ok := parsePush(dir, seg)
		if !ok {
			continue
		}
		names := localPushHooks
		if p.noVerify {
			names = names[1:]
		}
		out = append(out, executable(hooksDir(ctx, p.args()...), names, false)...)
		if p.remote == "" {
			p.remote = pushRemote(ctx, p)
		}
		if r := localRemote(ctx, p); r != "" {
			out = append(out, executable(hooksDir(ctx, repoFlag(r)...), remotePushHooks, true)...)
		}
	}
	return out
}

// redirect is an output or input redirection with its target: 2>&1, >log,
// 2> /dev/null, &>out. Left in, its & would split the command and its words
// would read as the push remote. The fd digits count only at a word start:
// in `git push r2>log` the remote is r2.
var redirect = regexp.MustCompile(`(?:(^|[\s;&|()])(?:\d+|&))?(?:>>?|<)(?:&(?:\d+|-)|\s*[^\s;&|()<>]+)`)

// shellSegments splits a command at ; & | and newlines into word lists,
// with redirections dropped and simple quotes stripped. It is not a shell
// parser: it only has to find the git words of an ordinary command line.
func shellSegments(command string) [][]string {
	var out [][]string
	command = redirect.ReplaceAllString(command, "${1} ")
	for s := range strings.FieldsFuncSeq(command, func(r rune) bool { return strings.ContainsRune(";&|\n()", r) }) {
		w := strings.Fields(s)
		for i := range w {
			w[i] = strings.Trim(w[i], `"'`)
		}
		if len(w) > 0 {
			out = append(out, w)
		}
	}
	return out
}

type push struct {
	dir, remote string
	// git holds the global options that move the repo or its hooks: they
	// go to every git fleet runs for this push.
	git      []string
	noVerify bool
}

// args addresses the pushing repo the way the command does.
func (p push) args(rest ...string) []string {
	return slices.Concat([]string{"-C", p.dir}, p.git, rest)
}

// parsePush reads `[env…] [wrapper…] git [-C d] [-c k=v] [--opt…] push [opts] [remote …]`.
func parsePush(dir string, w []string) (push, bool) {
	i := 0
	for i < len(w) && filepath.Base(w[i]) != "git" {
		i++
	}
	if i == len(w) {
		return push{}, false
	}
	p := push{dir: dir}
	for i++; i < len(w) && strings.HasPrefix(w[i], "-"); i++ {
		a, next := w[i], ""
		if i+1 < len(w) {
			next = w[i+1]
		}
		switch {
		case a == "-C":
			p.dir, i = pathArg(p.dir, next), i+1
		case a == "-c":
			// Only the hooks path: any other -c could run code in fleet's
			// own git calls before the user said yes.
			if k, _, _ := strings.Cut(next, "="); strings.EqualFold(k, "core.hooksPath") {
				p.git = append(p.git, "-c", next)
			}
			i++
		case a == "--git-dir" || a == "--work-tree":
			p.git, i = append(p.git, a+"="+pathArg(p.dir, next)), i+1
		case strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree="):
			k, v, _ := strings.Cut(a, "=")
			p.git = append(p.git, k+"="+pathArg(p.dir, v))
		}
	}
	if i >= len(w) || w[i] != "push" {
		return push{}, false
	}
	for i++; i < len(w); i++ {
		switch a := w[i]; {
		case a == "--no-verify":
			p.noVerify = true
		case a == "--repo" || a == "-o" || a == "--push-option" || a == "--receive-pack" || a == "--exec":
			if a == "--repo" && i+1 < len(w) {
				p.remote = w[i+1]
			}
			i++
		case strings.HasPrefix(a, "--repo="):
			p.remote = strings.TrimPrefix(a, "--repo=")
		case !strings.HasPrefix(a, "-"):
			p.remote = a
			return p, true
		}
	}
	return p, true
}

// pushRemote is the remote a bare `git push` goes to: the current branch's
// push remote (pushRemote, remote.pushDefault, its upstream's), else origin.
func pushRemote(ctx context.Context, p push) string {
	if ref, err := exec.CommandContext(ctx, "git", p.args("symbolic-ref", "-q", "HEAD")...).Output(); err == nil {
		b, err := exec.CommandContext(ctx, "git", p.args("for-each-ref", "--format=%(push:remotename)", strings.TrimSpace(string(ref)))...).Output()
		if r := strings.TrimSpace(string(b)); err == nil && r != "" {
			return r
		}
	}
	return "origin"
}

// localRemote is the repo dir p's remote points at when it is a path on this
// machine, "" for a network remote or one that does not exist.
func localRemote(ctx context.Context, p push) string {
	url := p.remote
	if b, err := exec.CommandContext(ctx, "git", p.args("remote", "get-url", "--push", p.remote)...).Output(); err == nil {
		url = strings.TrimSpace(string(b))
	}
	url = strings.TrimPrefix(url, "file://")
	if strings.Contains(url, "://") {
		return ""
	}
	if c := strings.IndexByte(url, ':'); c >= 0 && !strings.Contains(url[:c], "/") {
		return "" // scp-like host:path
	}
	r := pathArg(p.dir, url)
	if _, err := os.Stat(r); err != nil {
		return ""
	}
	return r
}

// repoFlag addresses repo r: a work tree with -C, a bare repo by --git-dir
// (safe.bareRepository=explicit refuses -C into a bare repo).
func repoFlag(r string) []string {
	if _, err := os.Stat(filepath.Join(r, ".git")); err == nil {
		return []string{"-C", r}
	}
	return []string{"--git-dir=" + r}
}

// hooksDir asks git where the repo's hooks live, so core.hooksPath counts;
// "" when it is no repo.
func hooksDir(ctx context.Context, repo ...string) string {
	args := slices.Concat(repo, []string{"rev-parse", "--path-format=absolute", "--git-path", "hooks"})
	b, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// executable keeps the names that are executable files in dir.
func executable(dir string, names []string, remote bool) []Hook {
	if dir == "" {
		return nil
	}
	var out []Hook
	for _, n := range names {
		p := filepath.Join(dir, n)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			out = append(out, Hook{Name: n, Path: p, Remote: remote})
		}
	}
	return out
}

// pathArg resolves a path word of the command against base, expanding a
// leading ~ or $HOME the way the shell would have.
func pathArg(base, p string) string {
	for _, pre := range []string{"~", "$HOME", "${HOME}"} {
		if rest, ok := strings.CutPrefix(p, pre); ok && (rest == "" || rest[0] == '/') {
			if home, err := os.UserHomeDir(); err == nil {
				p = home + rest
			}
			break
		}
	}
	return abs(base, p)
}

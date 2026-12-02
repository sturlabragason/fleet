package worktree

import (
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/testenv"
)

// reads are the git commands that only read a repo. Under a test run,
// anything else in a real repo is refused (testenv.Refuse, ADR-280): a test
// that spawns into the package dir would otherwise add worktrees and
// fleet/<name> branches to the checkout the tests run from.
var reads = []string{
	"rev-parse", "status", "for-each-ref", "merge-base", "merge-tree", "log", "diff", "show",
	"ls-remote", "ls-files", "ls-tree", "cat-file", "rev-list", "show-ref", "diff-tree",
	"name-rev", "describe", "check-ignore", "var", "grep", "blame", "version", "patch-id",
}

// guard refuses a writing git command on dir during a test run.
func guard(dir string, args []string) error {
	if !writes(args) {
		return nil
	}
	sub, _ := subcommand(args)
	return testenv.Refuse("git "+sub, dir)
}

// subcommand is git's command word in args and the arguments after it.
func subcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c" || a == "-C":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a, args[i+1:]
		}
	}
	return "", nil
}

func writes(args []string) bool {
	sub, rest := subcommand(args)
	has := func(f ...string) bool {
		return slices.ContainsFunc(rest, func(a string) bool { return slices.Contains(f, a) })
	}
	switch sub {
	case "":
		return false
	case "worktree":
		return len(rest) == 0 || rest[0] != "list"
	case "branch":
		return !has("--list", "--show-current", "--contains", "--merged", "--no-merged")
	case "symbolic-ref":
		return has("-d", "--delete") || len(slices.DeleteFunc(slices.Clone(rest), func(a string) bool { return strings.HasPrefix(a, "-") })) > 1
	case "config":
		return !has("--get", "--get-all", "--get-regexp", "--list", "-l")
	case "remote":
		return len(rest) > 0 && rest[0] != "get-url" && rest[0] != "-v" && rest[0] != "show"
	}
	return !slices.Contains(reads, sub)
}

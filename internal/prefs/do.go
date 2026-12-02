package prefs

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

// DoOp is one [do.<name>] section of config.toml: a fleet command the
// admiral may run at once with fleet_wall action=run (ADR-263). Argv is the command
// after "fleet"; an element "{arg}" takes the call's argument.
type DoOp struct {
	Name, About string
	Argv        []string
}

// DoCommands are the fleet commands a [do.<name>] op may run, as whole
// verb paths: ones that change only the user's screen or read state.
// Anything that starts, stops or merges agents, runs a process, or answers
// for the user (exec, spawn, merge, deck answer, present off) stays out, so
// a config op is never a shell; bare watch is the resident watcher, so only
// watch --once. True: more words may follow the path, but never {arg} right
// after it, so the caller can't pick a verb; false: only literal flags.
var DoCommands = map[string]bool{
	"wall": true, "up": true, "watch --once": false, "ls": true, "info": true, "spend": true,
	"changes": true, "doctor": true, "version": true, "deck ls": true, "config explain": true,
	"present": false, "present on": false, "deck": false, "tips": false,
}

// allowed reports whether argv runs one of DoCommands: its longest
// matching verb path, then only what that path lets follow.
func allowed(argv []string) bool {
	for n := min(2, len(argv)); n > 0; n-- {
		more, ok := DoCommands[strings.Join(argv[:n], " ")]
		if !ok {
			continue
		}
		rest := argv[n:]
		if more {
			return len(rest) == 0 || rest[0] != "{arg}"
		}
		return !slices.ContainsFunc(rest, func(w string) bool { return !strings.HasPrefix(w, "-") })
	}
	return false
}

// DoOps reads the [do.<name>] sections, sorted by name. A section that
// asks for a command outside DoCommands is left out and named in err; the
// rest still load.
func DoOps() ([]DoOp, error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var ops []DoOp
	var bad []error
	for sec, kv := range d {
		name, ok := strings.CutPrefix(sec, "do.")
		if !ok || name == "" {
			continue
		}
		op := DoOp{Name: name, About: strings.TrimSpace(conf.Str(kv, "about")), Argv: conf.List(kv, "fleet")}
		if !allowed(op.Argv) {
			bad = append(bad, fmt.Errorf("[do.%s] fleet = %q: must be one of fleet %s", name, op.Argv, strings.Join(slices.Sorted(maps.Keys(DoCommands)), ", ")))
			continue
		}
		ops = append(ops, op)
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].Name < ops[j].Name })
	if len(bad) > 0 {
		return ops, fmt.Errorf("%s: %w", path, errors.Join(bad...))
	}
	return ops, nil
}

// Expand is the op's argv with arg in place of "{arg}". An op with no
// {arg} refuses an argument, one with it needs one, and an argument that
// looks like a flag is refused so it can't change what the command does.
func (o DoOp) Expand(arg string) ([]string, error) {
	takes := slices.Contains(o.Argv, "{arg}")
	switch {
	case takes && arg == "":
		return nil, fmt.Errorf("%s needs arg", o.Name)
	case !takes && arg != "":
		return nil, fmt.Errorf("%s takes no arg", o.Name)
	case strings.HasPrefix(arg, "-"):
		return nil, fmt.Errorf("%s: arg %q may not start with -", o.Name, arg)
	}
	out := make([]string, len(o.Argv))
	for i, a := range o.Argv {
		if a == "{arg}" {
			a = arg
		}
		out[i] = a
	}
	return out, nil
}

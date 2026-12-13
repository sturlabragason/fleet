package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os/exec"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/timew"
)

// Errand ops of fleet_wall (ADR-263): a fixed list of fleet commands the
// admiral runs at once, so an errand on the user's own screen (a dead
// overview, a page to open) needs no agent. Each op is Go or a fleet
// subcommand, never a shell; [do.<name>] in config.toml adds fleet
// subcommands (prefs.DoCommands) that action=run op=<name> runs. The
// tool-use ledger records every call (tool and action, ADR-260).

// doOp is one built-in op; arg names its argument, "" for none.
type doOp struct {
	about, arg string
	run        func(s *Server, ctx context.Context, arg string) (string, error)
}

var doOps = map[string]doOp{
	"overview": {"restart the overview pane (dead, frozen or gone)", "", (*Server).doOverview},
	"up":       {"fleet up --no-attach: put back the admiral, overview, watcher and key bindings", "", fleetOp("up", "--no-attach")},
	"layout":   {"re-apply the wall layout (fleet wall apply)", "", fleetOp("wall", "apply")},
	"refresh":  {"refresh every agent's status and border once (fleet watch --once)", "", fleetOp("watch", "--once")},
	"deck":     {"show fleet deck in the side column (the deck side pane)", "", (*Server).doDeck},
	"canvas":   {"open the live canvas of agents' visuals in the user's browser through the browser guard (ADR-332)", "", fleetOp("canvas", "open")},
	"open":     {"open a URL in the user's browser through the browser guard (refused while presenting, ADR-200)", "URL", (*Server).doOpen},
	"pomodoro": {"the user's pomodoro timer in its own side pane tile (ADR-286, ADR-336): fleet pomodoro arg", "start|pause|resume|skip|stop|status", (*Server).doPomodoro},
	"timer":    {"the user's timewarrior timer (ADR-301): fleet timer arg", timew.TimerUsage, (*Server).doTimer},
}

// doTimer runs fleet timer with arg's words; the CLI refuses a word that
// could be a flag.
func (s *Server) doTimer(ctx context.Context, arg string) (string, error) {
	return cliResult(s.runFleet(ctx, "", append([]string{"timer"}, strings.Fields(arg)...)...))
}

func (s *Server) doPomodoro(ctx context.Context, arg string) (string, error) {
	return cliResult(s.runFleet(ctx, "", "pomodoro", arg))
}

// doActions are the fleet_wall actions doCall handles, sorted.
func doActions() []string {
	return slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(doOps)), "ops", "run")))
}

func fleetOp(argv ...string) func(*Server, context.Context, string) (string, error) {
	return func(s *Server, ctx context.Context, _ string) (string, error) {
		out, err := cliResult(s.runFleet(ctx, "", argv...))
		if err == nil && out == "" {
			out = "ran fleet " + strings.Join(argv, " ")
		}
		return out, err
	}
}

// doCall runs fleet_wall's errand ops; ok is false when a.Action is not one.
func (s *Server) doCall(a args) (out string, ok bool, err error) {
	_, builtin := doOps[a.Action]
	if !builtin && a.Action != "ops" && a.Action != "run" {
		return "", false, nil
	}
	arg := strings.TrimSpace(a.Arg)
	cfg, cerr := prefs.DoOps()
	if a.Action == "ops" {
		return doList(cfg, cerr), true, nil
	}
	out, err = s.doRun(s.callCtx(), a.Action, strings.TrimSpace(a.Op), arg, cfg)
	logx.For("do").Info("errand op", "action", a.Action, "op", a.Op, "ok", err == nil)
	return out, true, err
}

func (s *Server) doRun(ctx context.Context, action, opName, arg string, cfg []prefs.DoOp) (string, error) {
	if op, ok := doOps[action]; ok {
		switch {
		case opName != "":
			return "", fmt.Errorf("%s takes no op (op is for action=run)", action)
		case op.arg == "" && arg != "":
			return "", fmt.Errorf("%s takes no arg", action)
		case op.arg != "" && arg == "":
			return "", fmt.Errorf("%s needs arg (%s)", action, op.arg)
		}
		return op.run(s, ctx, arg)
	}
	i := slices.IndexFunc(cfg, func(o prefs.DoOp) bool { return o.Name == opName })
	if i < 0 {
		return "", fmt.Errorf("unknown op %q: action=ops lists them", opName)
	}
	argv, err := cfg[i].Expand(arg)
	if err != nil {
		return "", err
	}
	return fleetOp(argv...)(s, ctx, "")
}

// doList is action=ops: the built-in ops, then the config ones and any
// config section that was refused.
func doList(cfg []prefs.DoOp, cerr error) string {
	var b strings.Builder
	for _, n := range slices.Sorted(maps.Keys(doOps)) {
		op := doOps[n]
		fmt.Fprintf(&b, "%s%s: %s\n", n, argNote(op.arg), op.about)
	}
	for _, o := range cfg {
		about := o.About
		if about == "" {
			about = "fleet " + strings.Join(o.Argv, " ")
		}
		arg := ""
		if slices.Contains(o.Argv, "{arg}") {
			arg = "arg"
		}
		fmt.Fprintf(&b, "%s%s: %s (config.toml)\n", o.Name, argNote(arg), about)
	}
	if cerr != nil {
		fmt.Fprintf(&b, "not loaded: %v\n", cerr)
	}
	return strings.TrimSpace(b.String())
}

func argNote(arg string) string {
	if arg == "" {
		return ""
	}
	return " <" + arg + ">"
}

// doOverview respawns every overview pane of the fleet session (a dead,
// quit or frozen TUI); with none, fleet up makes one.
func (s *Server) doOverview(ctx context.Context, _ string) (string, error) {
	panes, err := s.F.T.ListPanes("")
	if err != nil {
		return "", fmt.Errorf("list panes: %w", err)
	}
	var done []string
	for _, p := range panes {
		if p.Session != fleet.Session || (p.Role != "ov" && p.Role != fleet.RoleMirror) {
			continue
		}
		// No command: tmux runs the pane's own start command again.
		if _, err := s.F.T.Run("respawn-pane", "-k", "-t", p.ID); err != nil {
			return "", fmt.Errorf("respawn overview %s: %w", p.ID, err)
		}
		done = append(done, p.ID)
	}
	if len(done) > 0 {
		return "overview restarted in " + strings.Join(done, ", "), nil
	}
	if _, err := cliResult(s.runFleet(ctx, "", "up", "--no-attach")); err != nil {
		return "", fmt.Errorf("no overview pane; fleet up: %w", err)
	}
	return "no overview pane; fleet up made one", nil
}

// doDeck puts the deck side pane in the side column, opening the column
// if it is folded (ADR-305). `fleet deck` in a terminal is the full-screen
// deck, for a user who asks for it.
func (s *Server) doDeck(_ context.Context, _ string) (string, error) {
	w := s.wall()
	msg, err := sidepane.Show(s.F.T, w, fleet.Session, s.F.Exe, sidepane.DeckView)
	if err != nil {
		return "", fmt.Errorf("open the deck side pane: %w", err)
	}
	if w.SideFolded() {
		if _, err := sidepane.Fold(w, false, false); err != nil {
			return "", err
		}
		msg += "; side column unfolded"
	}
	return msg + " (j/k a card, y/n/s or 1-5 answers it)", nil
}

// doOpen opens an http(s) URL through the same browser guard every agent
// runs under (ADR-200), so presenting blocks it and the URL is handed over
// later.
func (s *Server) doOpen(ctx context.Context, arg string) (string, error) {
	u, err := url.Parse(arg)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("open: %q is not an http(s) URL", arg)
	}
	// ErrWaitDelay: the guard exited 0 but the browser it started kept the
	// output pipe open, so the page did open.
	if _, err := cliResult(s.runFleet(ctx, "", "browser-guard", "xdg-open", u.String())); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("open %s: %w; give the user the URL", u, err)
	}
	return "opened " + u.String() + " in the user's browser", nil
}

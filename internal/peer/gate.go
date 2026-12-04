package peer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
)

// agentEnv are variables that agent tools and fleet's own MCP server set in
// the processes they start: a command run with one of them set is an agent.
var agentEnv = []string{
	"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "COPILOT_AGENT_SESSION_ID", "COPILOT_CLI", "GEMINI_CLI",
	"FLEET_MCP_SERVED", "FLEET_MCP_PENDING", "FLEET_MCP_RELOADED",
}

// HumanGate returns nil when the caller is a person at a terminal outside any
// agent pane, else why not. `fleet peer approve` and `deny` call it; the board
// key does not (the TUI is the user).
func HumanGate(ctx context.Context) error {
	tags := func(socket, pane string) (string, string, error) { return paneTags(ctx, socket, pane) }
	anc := func() (string, error) {
		p, err := ancestor(ctx)
		return p.who, err
	}
	return humanGate(logx.Home(), term.IsTerminal(int(os.Stdin.Fd())), os.Getenv, tags, anc)
}

// pane is one fleet pane a process descends from: who it is, and for an
// admiral pane the admiral's name.
type pane struct{ who, admiral string }

// ancestor walks this process's parents and returns which agent or admiral
// pane one of them is, so clearing the environment ($TMUX_PANE, the agent
// variables) does not get a command started by an agent past the gate. A
// same-user process can still write the store directly; the gate stops a
// confused agent, it is not a boundary against a hostile one.
func ancestor(ctx context.Context) (pane, error) {
	panes := map[int]pane{}
	dirs := []string{"/tmp"}
	if d := os.Getenv("TMUX_TMPDIR"); d != "" && d != "/tmp" {
		dirs = append(dirs, d)
	}
	for _, d := range dirs {
		socks, _ := filepath.Glob(filepath.Join(d, fmt.Sprintf("tmux-%d", os.Getuid()), "fleet*"))
		for _, sock := range socks {
			cmd := exec.CommandContext(ctx, "tmux", "-S", sock, "list-panes", "-a", "-F", "#{pane_pid}\t#{@fleet_agent}\t#{@role}\t#{@fleet_admiral_name}")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				if e := stderr.String(); strings.Contains(e, "no server running") || strings.Contains(e, "error connecting") {
					continue // a stale socket
				}
				return pane{}, fmt.Errorf("list panes on %s: %w", filepath.Base(sock), err)
			}
			for l := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
				f := strings.Split(l, "\t")
				if len(f) != 4 {
					continue
				}
				pid, err := strconv.Atoi(f[0])
				if err != nil {
					continue
				}
				switch {
				case strings.TrimSpace(f[1]) != "":
					panes[pid] = pane{who: fmt.Sprintf("agent %q", strings.TrimSpace(f[1]))}
				case strings.TrimSpace(f[2]) == "sup":
					adm := strings.TrimSpace(f[3])
					if adm == "" {
						adm = board.Main
					}
					panes[pid] = pane{who: "an admiral", admiral: adm}
				}
			}
		}
	}
	if len(panes) == 0 {
		return pane{}, nil
	}
	pid := os.Getppid()
	for i := 0; pid > 1 && i < 64; i++ {
		if p, ok := panes[pid]; ok {
			return p, nil
		}
		next, err := parentPID(ctx, pid)
		if err != nil {
			return pane{}, err
		}
		pid = next
	}
	return pane{}, nil
}

// TaintGate refuses a fleet command that acts on agents when it runs from
// the pane of a tainted admiral (ADR-116 a): the CLI is the first thing an
// admiral reaches for when its MCP tools are refused. With no taint it does
// no tmux calls. While any admiral is tainted, a caller that can't be placed
// but looks like it runs in a fleet pane or an agent is refused too.
func TaintGate(ctx context.Context, home, cmd string) error {
	_, err := taintCaller(home, "fleet "+cmd, func() (pane, error) { return ancestor(ctx) }, os.Getenv)
	return err
}

// TaintMCP refuses `fleet mcp` started from a tainted admiral's pane under
// any identity but that admiral's own: another admiral's or an agent's
// server would carry no taint. The admiral's own server starts as usual.
func TaintMCP(ctx context.Context, home, admiral, agent string) error {
	return taintMCP(home, admiral, agent, func() (pane, error) { return ancestor(ctx) }, os.Getenv)
}

func taintMCP(home, admiral, agent string, anc func() (pane, error), env func(string) string) error {
	p, err := taintCaller(home, "", anc, env)
	if err != nil || p.admiral == "" {
		return err
	}
	if admiral == "" {
		admiral = board.Main
	}
	if t, ok := Taints(home)[p.admiral]; ok && (agent != "" || admiral != p.admiral) {
		return fmt.Errorf("refused: fleet mcp as %s from admiral %s, %s", firstNonEmpty(agent, admiral), p.admiral, TaintLine(t))
	}
	return nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// taintCaller places the caller while some admiral is tainted. With cmd set
// it refuses a caller from a tainted admiral's pane; either way it refuses
// one it can't place that looks like a fleet pane or an agent.
func taintCaller(home, cmd string, anc func() (pane, error), env func(string) string) (pane, error) {
	ts := Taints(home)
	if len(ts) == 0 {
		return pane{}, nil
	}
	what := cmd
	if what == "" {
		what = "this command"
	}
	p, err := anc()
	if err != nil {
		return p, fmt.Errorf("refused: %s while an admiral is tainted by remote text, and this process can't be placed (%w); the user clears it with `fleet peer clear`", what, err)
	}
	if p == (pane{}) && unplacedAgent(env) {
		return p, fmt.Errorf("refused: %s while an admiral is tainted by remote text, from a process that looks like an agent's but has no fleet pane among its parents; the user clears it with `fleet peer clear`", what)
	}
	if t, ok := ts[p.admiral]; ok && p.admiral != "" && cmd != "" {
		return p, fmt.Errorf("refused: %s from admiral %s, %s. Use the fleet_ MCP tool instead, with confirmed=true after the user's yes", cmd, p.admiral, TaintLine(t))
	}
	return p, nil
}

// unplacedAgent: an agent's variables are set, or $TMUX names a fleet
// socket, yet no fleet pane is among the parents (a detached process).
func unplacedAgent(env func(string) string) bool {
	for _, v := range agentEnv {
		if env(v) != "" {
			return true
		}
	}
	sock, _, _ := strings.Cut(env("TMUX"), ",")
	return sock != "" && strings.HasPrefix(filepath.Base(sock), "fleet")
}

// parentPID returns pid's parent from /proc, or from ps where there is none.
func parentPID(ctx context.Context, pid int) (int, error) {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i >= 0 {
			if f := strings.Fields(s[i+1:]); len(f) >= 2 {
				return strconv.Atoi(f[1])
			}
		}
		return 0, fmt.Errorf("parse /proc/%d/stat", pid)
	}
	out, err := exec.CommandContext(ctx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, fmt.Errorf("parent of %d: %w", pid, err)
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// paneTags returns the @fleet_agent and @role tags of pane on the tmux
// server at socket.
func paneTags(ctx context.Context, socket, pane string) (agent, role string, err error) {
	out, err := exec.CommandContext(ctx, "tmux", "-S", socket, "display-message", "-p", "-t", pane, "#{@fleet_agent}\t#{@role}").Output()
	if err != nil {
		return "", "", err
	}
	a, r, _ := strings.Cut(strings.TrimRight(string(out), "\n"), "\t")
	return strings.TrimSpace(a), strings.TrimSpace(r), nil
}

func humanGate(home string, tty bool, env func(string) string, tags func(socket, pane string) (string, string, error), ancestry func() (string, error)) error {
	const refuse = "refused: approving remote sends and clearing taint is for the user at a terminal, not an agent"
	for _, v := range agentEnv {
		if env(v) != "" {
			return fmt.Errorf("%s ($%s is set)", refuse, v)
		}
	}
	if !tty {
		return errors.New(refuse + " (stdin is not a terminal)")
	}
	if who, err := ancestry(); err != nil {
		return fmt.Errorf("%s (can't check the calling process: %w)", refuse, err)
	} else if who != "" {
		return fmt.Errorf("%s (started from the pane of %s)", refuse, who)
	}
	pane := env("TMUX_PANE")
	if pane == "" {
		return nil
	}
	b, err := board.NewStore(home).LoadChecked()
	if err != nil {
		return fmt.Errorf("%s (board unreadable: %w)", refuse, err)
	}
	sock, _, _ := strings.Cut(env("TMUX"), ",")
	onFleet := strings.HasPrefix(filepath.Base(sock), "fleet")
	for name, a := range b.Agents {
		if a.PaneID == pane && (onFleet || sock == "") {
			return fmt.Errorf("%s (this pane is agent %q)", refuse, name)
		}
	}
	if !onFleet {
		// Another tmux server (the user's own): fleet's pane ids don't apply.
		return nil
	}
	agent, role, err := tags(sock, pane)
	if err != nil {
		return fmt.Errorf("%s (can't check this pane: %w)", refuse, err)
	}
	if agent != "" {
		return fmt.Errorf("%s (this pane is agent %q)", refuse, agent)
	}
	if role == "sup" {
		return errors.New(refuse + " (this pane is an admiral)")
	}
	return nil
}

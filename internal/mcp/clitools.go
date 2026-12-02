package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	aifleet "github.com/sturlabragason/fleet"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/whatsnew"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// CLI-backed admiral tools (ADR-86): fleet commands whose work lives in the
// fleet binary's own command code (wall placement, git walks, admiral panes).
// The tool runs that command, so the MCP tool and the CLI can't drift apart.
// fleet_touching and fleet_changes call the internal packages the command
// itself uses instead, with the same text (ADR-113).

var cliToolDefs = []tool{
	{"fleet_takeover", "Move an idle acp agent's session into the tool's own screen (tmux), in the same wall slot; acp=true hands a tmux agent back to fleet's acp host. Use when the user wants the tool's real UI for an agent.", obj([]string{"name"}, map[string]any{
		"name": str("agent name"), "acp": map[string]any{"type": "boolean", "description": "move it back from tmux to the acp host"}})},
	{"fleet_touching", "Files other worktrees of a repo change (merge order: fewer touched files merges first). With files, only the overlaps (a file git merge-tree merges clean is marked so and is no overlap), plus code one dependency away (your X uses its Y) from the repo's code graph when it is fresh, as `fleet touching --graph`; graph=false turns that off, graph=true forces it.", obj([]string{"dir"}, map[string]any{
		"dir": str("a directory inside the repo (absolute)"), "files": strList("files to check for overlap, relative to dir; with graph and no files, the worktree's own changes"),
		"graph": map[string]any{"type": "boolean", "description": "code dependencies between the files, from the code graph (fleet graph); default: on with files when the graph is fresh"}})},
	{"fleet_worktrees", "A repo's leftover agent worktrees under <repo>.wt/: size, merged, dirty, the agent holding each. prune=true removes the merged ones no live or parked agent holds that are clean or hold only untracked result files, which it copies to <fleet home>/results/ first (git refuses other uncommitted work; never forced): ask the user first, confirmed=true only after an explicit yes.", obj([]string{"dir"}, map[string]any{
		"dir": str("the repo (absolute)"), "prune": map[string]any{"type": "boolean", "description": "remove the prunable worktrees"}, "confirmed": confirmedProp})},
	{"fleet_branches", "A repo's fleet/ branches on origin, merged or not, and the agent on each. prune=true deletes the merged ones no live, parked or recently closed agent is on, from origin: ask the user first, confirmed=true only after an explicit yes.", obj([]string{"dir"}, map[string]any{
		"dir": str("the repo (absolute)"), "prune": map[string]any{"type": "boolean", "description": "delete the merged branches from origin"}, "confirmed": confirmedProp})},
	{"fleet_admiral_add", "Start another admiral beside main (its own pane, agents and reports), only when the user asks. action=list lists them. client=claude-desktop instead adds a pane-less admiral that the user drives from Claude Desktop: it writes Claude Desktop's config (backed up first), so it needs confirmed=true.", obj([]string{"name"}, map[string]any{
		"name": str("new admiral name"), "profile": str("tool profile (default: main's), see fleet_profiles"),
		"client": map[string]any{"type": "string", "enum": []string{"claude-desktop"}, "description": "an MCP client outside tmux to hook up as this admiral (ADR-159)"}, "confirmed": confirmedProp})},
	{"fleet_admiral_close", "Close another admiral (main only, only when the user asks): its pane closes and its agents and unread reports come to main.", obj([]string{"name"}, map[string]any{
		"name": str("admiral name")})},
	{"fleet_theme", "Fleet's colour theme, only when the user asks to see or change it: without name, the numbered list (* = in use); with a name or a number from that list (\"use theme 3\", \"use Tokyo Night\": tokyo-night), it sets [defaults] theme and every pane redraws in a few seconds. `fleet theme preview` writes a page with every theme on a mock wall.", obj(nil, map[string]any{
		"name": str("theme name or list number; empty to list")})},
	{"fleet_changes", "What's new in fleet: the running version and its latest changelog lines, newest first. Use when the user asks what changed, or after [fleet updated] or [fleet upgraded itself].", obj(nil, map[string]any{
		"limit": map[string]any{"type": "integer", "description": "lines to return (default 15)"}})},
	{"fleet_recall", "What was the user doing on a topic, without spawning: the agent reports and notes that mention it, and the matching Copilot CLI and Claude Code sessions on this machine (through cass, when installed), newest first, with the agent and repo. Without query: the day digest (what waits on the user, what got done by area, what is on the board, sessions outside fleet). Use for \"where was I on X\", \"what did we decide about X\", \"what happened today\". With dir, a query naming code (a path, pkg.Func, an exported name) also lists the commits to it on main and which agent merged each, for \"what touched X\".", obj(nil, map[string]any{
		"query": str("words to look for; empty for the day digest"),
		"dir":   str("a repo (absolute): also answer what touched the code the query names"),
		"days":  map[string]any{"type": "integer", "description": "only the last N days (digest: default 1)"},
		"limit": map[string]any{"type": "integer", "description": "hits per section (default 5; the CLI gives 10)"}})},
}

// cliTimeout bounds one CLI-backed call; a git walk over many worktrees or a
// push to origin may take a while, but never block the MCP loop for good.
const cliTimeout = 2 * time.Minute

// runFleet runs `<fleet binary> args...` in dir and returns its combined
// output and exit code; err is set only when it could not run or timed out.
func (s *Server) runFleet(ctx context.Context, dir string, args ...string) (string, int, error) {
	if s.RunCLI != nil {
		return s.RunCLI(ctx, dir, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.F.Exe, args...)
	cmd.Dir = dir
	// git children inherit the output pipe; don't wait on them past the kill.
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		return out.String(), ee.ExitCode(), nil
	}
	if err != nil {
		return out.String(), -1, fmt.Errorf("fleet %s: %w", args[0], err)
	}
	return out.String(), 0, nil
}

// cliResult turns a run into a tool result: a non-zero exit is an error
// carrying the command's own message.
func cliResult(out string, code int, err error) (string, error) {
	out = strings.TrimSpace(out)
	if err != nil {
		return out, err
	}
	if code != 0 {
		if out == "" {
			out = fmt.Sprintf("exit %d", code)
		}
		return "", errors.New(out)
	}
	return out, nil
}

func absDir(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("dir must be an absolute path")
	}
	return nil
}

// cliCall runs the tools of cliToolDefs; a cancel from the client stops
// the command.
func (s *Server) cliCall(name string, a args) (string, error) {
	ctx := s.callCtx()
	switch name {
	case "fleet_takeover":
		if a.Name == "" {
			return "", fmt.Errorf("name is required")
		}
		if err := s.scope(a.Name); err != nil {
			return "", err
		}
		argv := []string{"takeover", a.Name}
		if a.ACP {
			argv = append(argv, "--acp")
		}
		return cliResult(s.runFleet(ctx, "", argv...))
	case "fleet_touching":
		if err := absDir(a.Dir); err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(ctx, cliTimeout)
		defer cancel()
		use, note := graph.Auto(ctx, s.F.Home, a.Dir, a.Files, a.Graph)
		if use {
			return touchingGraph(ctx, s.F.Home, a.Dir, a.Files, fleet.ResultFiles(s.F.Store.Load()), a.Graph == nil)
		}
		ws, overlap, left, err := worktree.Touching(ctx, a.Dir, a.Dir, a.Files, fleet.ResultFiles(s.F.Store.Load()), false)
		if err != nil {
			return "", err
		}
		out := strings.TrimSpace(worktree.TouchingText(ws, len(a.Files) > 0, left))
		switch {
		case overlap:
			out = "overlap:\n" + out
		case out == "":
			out = "no other worktree changes files"
		}
		if note != "" {
			out += "\n" + note
		}
		return out, nil
	case "fleet_worktrees", "fleet_branches":
		if err := absDir(a.Dir); err != nil {
			return "", err
		}
		argv := []string{strings.TrimPrefix(name, "fleet_"), "--repo", a.Dir}
		if a.Prune && prefs.Confirm("prune") {
			ask := "Remove the merged agent worktrees of " + a.Dir + "?"
			if name == "fleet_branches" {
				ask = "Delete the merged fleet/ branches of " + a.Dir + " from origin?"
			}
			if err := s.confirm(gate{tool: name, why: "prune removes them; list first without prune, then ", ask: ask}, a); err != nil {
				return "", err
			}
			argv = append(argv, "--prune")
		}
		return cliResult(s.runFleet(ctx, a.Dir, argv...))
	case "fleet_admiral_add":
		if strings.TrimSpace(a.Name) == "" {
			return "", fmt.Errorf("name is required")
		}
		if a.Client != "" {
			return s.connectClient(ctx, a)
		}
		argv := []string{"admiral", "add", a.Name}
		if a.Profile != "" {
			argv = append(argv, "--profile", a.Profile)
		}
		return cliResult(s.runFleet(ctx, "", argv...))
	case "fleet_admiral_close":
		if strings.TrimSpace(a.Name) == "" {
			return "", fmt.Errorf("name is required")
		}
		if s.Me() != board.Main {
			return "", fmt.Errorf("only main closes an admiral; ask main or the user")
		}
		return cliResult(s.runFleet(ctx, "", "admiral", "close", a.Name))
	case "fleet_theme":
		argv := []string{"theme"}
		if n := strings.TrimSpace(a.Name); n == "preview" {
			return "", fmt.Errorf("preview writes an HTML page: run fleet theme preview <file.html> in a shell and publish the file")
		} else if n != "" {
			argv = append(argv, n)
		}
		return cliResult(s.runFleet(ctx, "", argv...))
	case "fleet_recall":
		return s.recall(ctx, a)
	}
	// fleet_changes
	es := whatsnew.List(aifleet.Changelog, whatsnew.Repo())
	out := strings.TrimSpace(whatsnew.Text(whatsnew.Version(), es, whatsnew.NewIDs(es)))
	n := a.Limit
	if n <= 0 {
		n = 15
	}
	if lines := strings.Split(out, "\n"); len(lines) > n {
		out = strings.Join(lines[:n], "\n") + fmt.Sprintf("\n(%d more lines: limit=N for more)", len(lines)-n)
	}
	return out, nil
}

// touchingGraph is fleet_touching with the graph, the text of `fleet
// touching --graph` run in dir; auto: fleet chose the graph (ADR-165).
func touchingGraph(ctx context.Context, home, dir string, files, ignore []string, auto bool) (string, error) {
	cs, err := graph.Touching(ctx, home, dir, dir, files, ignore, "touching", auto)
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(graph.CouplingText(cs))
	if graph.Overlaps(cs) {
		return "overlap:\n" + out, nil
	}
	return out, nil
}

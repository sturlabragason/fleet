package fleet

import (
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
)

// WatchPaths are the files whose mtime means an agent did something, for the
// watcher's event check (DESIGN §7c, ADR-49):
//
//   - ~/.fleet/status, the directory the tools' own hooks write into. One
//     stat covers every hook-driven agent, whatever its name.
//   - ~/.fleet/status/subs, where the hooks keep subagents (ADR-99).
//   - each agent's session event log (copilot's events.jsonl, Claude's
//     session jsonl): the tool appends to it as it works, so its size moves
//     on every turn, tool call and subagent.
//
// Resolved session globs are cached: the directory a tool files a session
// under does not change while the agent runs. agents is the board the last
// Refresh returned, so the watcher does not parse board.json again for it
// (ADR-138).
func (f *Fleet) WatchPaths(agents []*board.Agent) []string {
	out := []string{status.StateDir(f.Home), status.SubsDir(f.Home)}
	seen := map[string]bool{}
	for _, a := range agents {
		for _, p := range f.sessionLogs(a) {
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out[2:])
	return out
}

// sessionLogs are the on-disk logs of one agent's session.
func (f *Fleet) sessionLogs(a *board.Agent) []string {
	if a.SessionID == "" || pending(a.Status) {
		return nil
	}
	p := f.Profiles[a.Profile]
	var out []string
	if l := p.SubagentLogPath(a.SessionID); l != "" {
		out = append(out, l)
	} else if a.ACP() {
		out = append(out, acphost.TranscriptPath(f.Home, a.Name))
	}
	if g := p.SessionGlob(a.SessionID); g != "" {
		out = append(out, f.resolveGlob(a.Name, g))
	}
	return out
}

// resolveGlob expands a session glob once per agent and remembers the answer;
// an unmatched glob is retried next time, since the file appears a moment
// after the tool starts.
func (f *Fleet) resolveGlob(agent, g string) string {
	f.globMu.Lock()
	defer f.globMu.Unlock()
	if p, ok := f.globs[agent]; ok && p != "" {
		return p
	}
	m, err := filepath.Glob(g)
	if err != nil || len(m) == 0 {
		return ""
	}
	sort.Strings(m)
	if f.globs == nil {
		f.globs = map[string]string{}
	}
	f.globs[agent] = m[0]
	return m[0]
}

// hookState is the last thing an agent's own hooks said about it
// (~/.fleet/status/<name>.json, DESIGN §4). An agent whose tool sends hooks
// has its status decided by them (ADR-205): the screen, which matched
// screen (empty when it matched nothing), keeps only what no hook reports.
// ok=false when there is no hook state, or when:
//
//   - the screen shows a menu, prompt, modal or error (Waiting or Error):
//     a folder-trust dialog or an API error fires no hook;
//   - the hook says waiting, or working over an idle screen, and the pane
//     changed after it: no hook fires when a question is answered in the
//     pane, nor on Esc, /clear or /compact, the screen shows it. A screen
//     that matched nothing never clears a hook;
//   - the hook says working and is older than HookWorkingMax: a tool killed
//     mid-tool-call leaves its last PreToolUse behind (ADR-49). An error
//     hook (StopFailure, ErrorOccurred) ages out the same way, so a stopped
//     agent reads idle again and its wakes and usage-limit continue fire.
func (f *Fleet) hookState(a *board.Agent, screen status.Status) (status.State, bool) {
	s, ok := status.ReadState(status.StateDir(f.Home), a.Name)
	if !ok || screen == status.Waiting || screen == status.Error {
		return status.State{}, false
	}
	yields := s.Status == status.Waiting && screen != "" || s.Status == status.Working && screen == status.Idle
	if yields && !s.At.After(a.LastChange) {
		return status.State{}, false
	}
	if (s.Status == status.Working || s.Status == status.Error) && time.Since(s.At) > HookWorkingMax {
		return status.State{}, false
	}
	return s, true
}

// HookWorkingMax is how long a hook may hold an agent at "working" or
// "error" with no newer evidence; after that the screen decides again
// (ADR-49, ADR-205).
const HookWorkingMax = 2 * time.Minute

// applyHook lets a hook decide the status and, for a prompt, the line shown
// as waiting_for.
func applyHook(a *board.Agent, s status.State) status.Status {
	if s.WaitingFor != "" {
		a.LastLine = status.Cut(s.WaitingFor, 200)
	}
	logx.For("status").Debug("hook state", "agent", a.Name, "event", s.Event, "status", s.Status)
	return s.Status
}

// waitsOnBackground reports whether an agent whose hook says its turn ended
// still waits on background jobs it started: shells or MCP calls from the
// transcript, or running subagents. Claude wakes it when they end, so it is
// working, not stopped without a report, for up to status.BackgroundMax after
// its turn ended (ADR-217). The tile says so.
func waitsOnBackground(a *board.Agent, hs status.State, now time.Time) bool {
	if now.Sub(hs.At) >= status.BackgroundMax {
		return false
	}
	n := len(status.StillBackground(hs)) + status.RecentRunning(a.Subagents, now)
	if n == 0 {
		return false
	}
	a.LastLine = "waiting on " + strconv.Itoa(n) + " background job"
	if n > 1 {
		a.LastLine += "s"
	}
	return true
}

// forgetHook drops an agent's hook state, so a new agent of the same name
// never inherits it.
func (f *Fleet) forgetHook(name string) {
	status.DropState(status.StateDir(f.Home), name)
	status.DropHookSubs(f.Home, name)
	status.DropStopBlock(f.Home, name)
}

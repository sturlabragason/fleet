package tools

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Vars are substituted into command and args. PeerMCP and PeerMCPClaude are
// the peer MCP configs (see PeerMCP); when both are empty PeerArgs are left
// out. Hooks is the status-hook settings (see ClaudeHooks); when empty
// HookArgs are left out.
//
// MCPOff are the user's global MCP servers to switch off with UserMCPOff
// (see UserMCP). Plugin is the agent's fleet plugin dir (see WithPlugin);
// when empty PluginArgs are left out.
type Vars struct {
	Fleet, Name, ID, PeerMCP, PeerMCPClaude, Hooks string
	MCPOff                                         []string
	Plugin                                         string
}

func (v Vars) expand(s string) string {
	return strings.NewReplacer("{fleet}", v.Fleet, "{name}", v.Name, "{id}", v.ID,
		"{peer_mcp_claude}", v.PeerMCPClaude, "{peer_mcp}", v.PeerMCP, "{hooks}", v.Hooks,
		"{plugin}", v.Plugin).Replace(s)
}

// WithPlugin returns v loading the plugin dir for profile p: its hooks
// replace the hook settings, and with plugin_mcp its .mcp.json replaces the
// peer args (ADR-99). Call Fenced after it.
func (v Vars) WithPlugin(dir string, p Profile) Vars {
	v.Plugin, v.Hooks = dir, ""
	if p.PluginMCP {
		v.PeerMCP, v.PeerMCPClaude = "", ""
	}
	return v
}

// hookEvents are the Claude Code events worth a status update: the turn
// ending, a prompt or idle nudge, and the start of work. More would only
// repeat "working".
var hookEvents = []string{"Stop", "Notification", "UserPromptSubmit", "PreToolUse", "SessionStart"}

// ClaudeHooks is a Claude Code settings document that calls
// `exe hook <event> --agent name` on each of hookEvents. It is passed to
// `claude --settings`, which merges it over the user's own settings for that
// one process only (ADR-49): fleet never edits ~/.claude/settings.json.
func ClaudeHooks(exe, name string) string { return ClaudeSettings(exe, name, "") }

// ClaudeSettings is ClaudeHooks plus, when fence names a dir, the write
// fence (ADR-79): Write, Edit and NotebookEdit refuse paths outside the
// working dir and the fence dirs, in every permission mode. The first is the
// agent's <repo>.wt/ dir, so its own worktree and a throwaway one beside it
// stay writable and the main checkout, home and other repos do not; the
// rest are fleet's own files the agent edits, such as its todo list's dir
// (ADR-283).
func ClaudeSettings(exe, name string, fence ...string) string {
	hooks := map[string]any{}
	for _, e := range hookEvents {
		cmd := map[string]any{"type": "command",
			"command": Quote(exe) + " hook " + strings.ToLower(e) + " --agent " + Quote(name)}
		hooks[e] = []any{map[string]any{"hooks": []any{cmd}}}
	}
	doc := map[string]any{"hooks": hooks}
	if ds := fenceDirs(fence); ds != nil {
		doc["permissions"] = map[string]any{"blockWritesOutsideWorkingDirectories": true,
			"additionalDirectories": ds}
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

// ClaudeFence is the Claude settings document with the write fence for
// fence and no hooks, for an agent whose hooks are in its plugin (ADR-99);
// "" when fence names no dir.
func ClaudeFence(fence ...string) string {
	ds := fenceDirs(fence)
	if ds == nil {
		return ""
	}
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{
		"blockWritesOutsideWorkingDirectories": true, "additionalDirectories": ds}})
	return string(b)
}

// fenceDirs is the fence's non-empty dirs, nil when its first, the
// worktree dir, is "": no fence at all.
func fenceDirs(fence []string) []string {
	if len(fence) == 0 || fence[0] == "" {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(fence), func(d string) bool { return d == "" })
}

// Fenced returns v with the Claude settings carrying the write fence for
// dirs (see ClaudeSettings); with a plugin, the fence alone (ClaudeFence).
func (v Vars) Fenced(dirs ...string) Vars {
	switch {
	case v.Plugin != "":
		v.Hooks = ClaudeFence(dirs...)
	case fenceDirs(dirs) != nil:
		v.Hooks = ClaudeSettings(v.Fleet, v.Name, dirs...)
	}
	return v
}

// PeerMCP returns the one-server MCP configs that run `exe mcp --agent name`
// as "fleet-peer": copilot's schema (type local, tools) and Claude's (stdio).
func PeerMCP(exe, name string) (copilot, claude string) {
	args := []string{"mcp", "--agent", name}
	cp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fleet-peer": map[string]any{
		"type": "local", "command": exe, "args": args, "tools": []string{"*"}}}})
	cl, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fleet-peer": map[string]any{
		"type": "stdio", "command": exe, "args": args}}})
	return string(cp), string(cl)
}

// AgentVars are the Vars for launching agent name: fleet exe, id, peer MCP
// and status hooks.
func AgentVars(exe, name, id string) Vars {
	cp, cl := PeerMCP(exe, name)
	return Vars{Fleet: exe, Name: name, ID: id, PeerMCP: cp, PeerMCPClaude: cl, Hooks: ClaudeHooks(exe, name)}
}

// SessionGlob returns SessionPath with {id} substituted and a leading ~ expanded.
func (p Profile) SessionGlob(id string) string { return expandPath(p.SessionPath, id) }

// SubagentLogPath returns SubagentLog for a session id ("" when unset or id is empty).
func (p Profile) SubagentLogPath(id string) string {
	if p.SubagentLog == "" || id == "" {
		return ""
	}
	return expandPath(p.SubagentLog, id)
}

func expandPath(s, id string) string {
	g := strings.ReplaceAll(s, "{id}", id)
	if g == "~" || strings.HasPrefix(g, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			g = home + g[1:]
		}
	}
	return g
}

// SessionMatches returns the paths where the session id is stored (nil when
// SessionPath is unset or nothing matches).
func (p Profile) SessionMatches(id string) []string {
	if p.SessionPath == "" || id == "" {
		return nil
	}
	m, _ := filepath.Glob(p.SessionGlob(id))
	return m
}

// NewUUID returns a random v4 UUID.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

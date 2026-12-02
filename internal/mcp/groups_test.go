package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		name, args, tool, out, err string
	}{
		{"fleet_status", `{"plan":"p"}`, "fleet_status", `{"plan":"p"}`, ""},
		{"fleet_admiral", `{"action":"list"}`, "fleet_admirals", `{}`, ""},
		{"fleet_admiral", `{"action":"give","name":"a","to":"b"}`, "fleet_handover", `{"name":"a","to":"b"}`, ""},
		{"fleet_repo", `{"action":"adr_claim","dir":"/r","agent":"x"}`, "fleet_adr", `{"action":"claim","agent":"x","dir":"/r"}`, ""},
		{"fleet_help", `{"tool":"fleet_send"}`, "fleet_help", `{"tool":"fleet_send"}`, ""},
		{"fleet_help", `{"topic":"changes","limit":3}`, "fleet_changes", `{"limit":3}`, ""},
		{"fleet_help", `null`, "fleet_help", `{}`, ""},
		{"fleet_admiral", `{}`, "", "", "action must be one of list, add"},
		{"fleet_mail", `{"action":"nope"}`, "", "", "action must be one of send"},
		{"fleet_mail", `{"action":7}`, "", "", "action must be a string"},
		{"fleet_mail", `{"action":"send","to":"b"}`, "", "", "fleet_mail action=send: text is required"},
		{"fleet_admiral", `{"action":"give","name":"a","to":""}`, "", "", "to is required"},
		{"fleet_repo", `{"action":"worktrees","prune":true}`, "", "", "dir is required"},
		// confirmed is left to the member's gate, which words the refusal for this client.
		{"fleet_mail", `{"action":"respond","from":"b","decision":"grant"}`, "fleet_access_respond", `{"decision":"grant","from":"b"}`, ""},
	} {
		tool, out, err := resolve(c.name, json.RawMessage(c.args))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %s: err %v, want %q", c.name, c.args, err, c.err)
			}
			continue
		}
		if err != nil || tool != c.tool || string(out) != c.out {
			t.Errorf("%s %s = %s %s %v, want %s %s", c.name, c.args, tool, out, err, c.tool, c.out)
		}
	}
}

// groupCases are every group action with the arguments a call needs, and
// whether fleet_batch may run it, as it may run the member it stands for.
var groupCases = []struct {
	tool  string
	args  map[string]any
	batch bool
}{
	{"fleet_admiral", map[string]any{"action": "list"}, true},
	{"fleet_admiral", map[string]any{"action": "add", "name": "x"}, false},
	{"fleet_admiral", map[string]any{"action": "add", "name": "x", "client": "claude-desktop"}, false},
	{"fleet_admiral", map[string]any{"action": "close", "name": "x"}, false},
	{"fleet_admiral", map[string]any{"action": "profile", "profile": "fake"}, false},
	{"fleet_admiral", map[string]any{"action": "handoff", "summary": "s"}, false},
	{"fleet_admiral", map[string]any{"action": "give", "name": "a", "to": "b"}, false},
	{"fleet_admiral", map[string]any{"action": "request", "name": "a"}, false},
	{"fleet_admiral", map[string]any{"action": "theme", "name": "aura"}, false},
	{"fleet_mail", map[string]any{"action": "send", "to": "b", "text": "t"}, false},
	{"fleet_mail", map[string]any{"action": "inbox"}, true},
	{"fleet_mail", map[string]any{"action": "access", "limit": 3}, true},
	{"fleet_mail", map[string]any{"action": "request", "to": "b", "reason": "r"}, false},
	{"fleet_mail", map[string]any{"action": "respond", "from": "b", "decision": "grant"}, false},
	{"fleet_mail", map[string]any{"action": "revoke", "name": "b"}, false},
	{"fleet_repo", map[string]any{"action": "touching", "dir": "/r"}, true},
	{"fleet_repo", map[string]any{"action": "worktrees", "dir": "/r"}, true},
	{"fleet_repo", map[string]any{"action": "worktrees", "dir": "/r", "prune": true}, false},
	{"fleet_repo", map[string]any{"action": "branches", "dir": "/r"}, true},
	{"fleet_repo", map[string]any{"action": "branches", "dir": "/r", "prune": true}, false},
	{"fleet_repo", map[string]any{"action": "adr_list", "dir": "/r"}, true},
	{"fleet_repo", map[string]any{"action": "adr_claim", "dir": "/r", "agent": "x"}, false},
	{"fleet_repo", map[string]any{"action": "adr_release", "dir": "/r", "number": 7}, false},
	{"fleet_repo", map[string]any{"action": "checkpoints", "name": "a"}, true},
	{"fleet_repo", map[string]any{"action": "rollback", "name": "a", "number": 2}, false},
	{"fleet_help", map[string]any{"tool": "fleet_send"}, true},
	{"fleet_help", map[string]any{"topic": "changes"}, true},
	{"fleet_help", map[string]any{"topic": "instructions"}, false},
}

// Every action of every group is covered by groupCases, so a new action
// can't skip the per-action checks below.
func TestGroupCasesCoverEveryAction(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range groupCases {
		sel, _ := c.args["action"].(string)
		if c.tool == "fleet_help" {
			sel, _ = c.args["topic"].(string)
		}
		seen[c.tool+" "+sel] = true
	}
	for _, g := range toolGroups {
		for _, a := range g.actions {
			if !seen[g.name+" "+a.value] {
				t.Errorf("no groupCases entry for %s %s=%s", g.name, g.by, a.value)
			}
		}
	}
}

// fleet_batch judges a group call as the member it stands for: a read
// action stays batchable and a write is refused, per action, never per tool.
func TestGroupBatchPerAction(t *testing.T) {
	for _, c := range groupCases {
		raw, _ := json.Marshal(c.args)
		tool, args, err := resolve(c.tool, raw)
		if err != nil {
			t.Fatalf("%s %s: %v", c.tool, raw, err)
		}
		viaGroup := batchAllowed(batchOp{tool, args})
		direct := batchAllowed(batchOp{tool, args}) // the member called by its own name
		if (viaGroup == nil) != c.batch || (direct == nil) != (viaGroup == nil) {
			t.Errorf("%s %s (%s): batch err %v, want batchable %v", c.tool, raw, tool, viaGroup, c.batch)
		}
	}
	// End to end: a batch runs a group's read action and refuses its writes.
	s := gateServer(t, "", "")
	out, err := s.batch(json.RawMessage(`{"ops":[{"tool":"fleet_repo","args":{"action":"worktrees","dir":"/r","prune":true,"confirmed":true}},{"tool":"fleet_admiral","args":{"action":"close","name":"x"}},{"tool":"fleet_mail","args":{"action":"access"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"## fleet_repo (error)\nnot read-only: call fleet_worktrees on its own", "## fleet_admiral (error)\nnot read-only", "## fleet_mail\n"} {
		if !strings.Contains(out, w) {
			t.Errorf("batch: no %q in\n%s", w, out)
		}
	}
}

// An unknown admiral is refused every identity-bound action through its
// group, as through the member's own name.
func TestGroupIdentityPerAction(t *testing.T) {
	s := gateServer(t, "", "")
	s.Admiral = Unknown
	for _, c := range groupCases {
		raw, _ := json.Marshal(c.args)
		tool, _, err := resolve(c.tool, raw)
		if err != nil {
			t.Fatal(err)
		}
		if !identityBound[tool] {
			continue // a read: it would run, which this test doesn't need
		}
		out, isErr := callText(t, s, c.tool, c.args)
		if !isErr || !strings.Contains(out, "admiral identity unknown") {
			t.Errorf("%s %s (%s) with no identity: %q", c.tool, raw, tool, out)
		}
	}
}

// Each confirmation gate holds through its group, with the same refusal as
// the member's own name: prune and the Claude Desktop connect need the
// user's yes.
func TestGroupConfirmPerAction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	s := gateServer(t, "", "")
	for _, c := range []struct {
		tool   string
		args   map[string]any
		member string
	}{
		{"fleet_repo", map[string]any{"action": "worktrees", "dir": dir, "prune": true}, "fleet_worktrees"},
		{"fleet_repo", map[string]any{"action": "branches", "dir": dir, "prune": true}, "fleet_branches"},
		{"fleet_admiral", map[string]any{"action": "add", "name": "x", "client": "claude-desktop"}, "fleet_admiral_add"},
	} {
		out, isErr := callText(t, s, c.tool, c.args)
		margs := map[string]any{}
		for k, v := range c.args {
			if k != "action" {
				margs[k] = v
			}
		}
		want, _ := callText(t, s, c.member, margs)
		if !isErr || !strings.HasPrefix(out, "not confirmed: ") || firstLine(out) != firstLine(want) {
			t.Errorf("%s %v: %q, want the member's refusal %q", c.tool, c.args, out, want)
		}
	}
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }

// A group never holds a tool that Claude Code's own prompt gates by name:
// the client sees one name per group, so its prompt could not tell a
// gated action from a read.
func TestGroupsHoldNoNativeGatedTool(t *testing.T) {
	for _, g := range toolGroups {
		for _, a := range g.actions {
			if nativeGated[a.tool] {
				t.Errorf("%s %s=%s runs %s, which is nativeGated", g.name, g.by, a.value, a.tool)
			}
		}
	}
}

// A group's hints are its worst action's: never read-only when any action
// writes, destructive when any action is.
func TestGroupHints(t *testing.T) {
	for _, g := range toolGroups {
		h := toolMetas[g.name].hints
		for _, a := range g.actions {
			m := toolMetas[a.tool].hints
			if m == nil || !m.ReadOnly {
				if h.ReadOnly {
					t.Errorf("%s is read-only but %s writes", g.name, a.tool)
				}
			}
			if m != nil && m.Destructive && !h.Destructive {
				t.Errorf("%s is not destructive but %s is", g.name, a.tool)
			}
		}
	}
	if !toolMetas["fleet_help"].hints.ReadOnly {
		t.Error("fleet_help lost its read-only hint")
	}
}

// Listed grouped, every confirmation sentence and parameter of every member
// survives, under every client and [confirm] setting, labelled with its
// action.
func TestGroupListKeepsConfirmation(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[confirm]\nclose = false\nprune = false\nconnect = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	native, _ := gateServer(t, "claude-code", "2.1.246").servedDefs(true)
	plain := toolDefs
	free := func() []tool { t.Setenv("FLEET_CONFIG", cfg); return askFree(closeFree(toolDefs)) }()
	for v, defs := range map[string][]tool{"plain": plain, "free": free, "dialog": dialogTools(toolDefs), "native": native} {
		listed := map[string]tool{}
		for _, d := range collapse(defs, shortTool) {
			listed[d.Name] = d
		}
		for _, full := range defs {
			g, ok := groupOf(full.Name)
			if !ok {
				continue
			}
			if _, alias := listed[full.Name]; alias {
				t.Errorf("%s: member %s is listed", v, full.Name)
			}
			gd := listed[g.name]
			for _, s := range sentences(full.Description) {
				if keep(s) && !strings.Contains(gd.Description, s) {
					t.Errorf("%s %s (in %s) dropped %q", v, full.Name, g.name, s)
				}
			}
			props, _ := full.InputSchema["properties"].(map[string]any)
			gprops, _ := gd.InputSchema["properties"].(map[string]any)
			for name, p := range props {
				d, _ := p.(map[string]any)["description"].(string)
				if name == "action" && full.Name == "fleet_adr" {
					continue
				}
				gp, ok := gprops[name].(map[string]any)
				if !ok {
					t.Errorf("%s %s: %s lost parameter %s", v, g.name, full.Name, name)
					continue
				}
				if gd, _ := gp["description"].(string); (keepParams[name] || keep(d)) && !strings.Contains(gd, d) {
					t.Errorf("%s %s.%s: %q lost %q", v, g.name, name, gd, d)
				}
			}
		}
	}
}

// fleet_help answers for a group and for each member's old name.
func TestHelpGroups(t *testing.T) {
	s := gateServer(t, "", "")
	idx, err := s.helpCall(nil)
	if err != nil || !strings.Contains(idx, "fleet_repo: ") || strings.Contains(idx, "fleet_worktrees: ") {
		t.Fatalf("index %q %v", idx, err)
	}
	for tool, want := range map[string]string{
		"fleet_repo":      "action=worktrees: A repo's leftover agent worktrees",
		"fleet_worktrees": "fleet_worktrees: A repo's leftover agent worktrees",
		"fleet_admiral":   "- action (string, required) one of [list add close profile handoff give request theme]",
	} {
		out, err := s.helpCall(json.RawMessage(`{"tool":"` + tool + `"}`))
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%s: no %q in %q %v", tool, want, out, err)
		}
	}
}

// Old names stay hidden aliases: not listed, still served.
func TestGroupAliasesHidden(t *testing.T) {
	names := ToolNames()
	for _, g := range toolGroups {
		if !slices.Contains(names, g.name) {
			t.Errorf("%s not listed", g.name)
		}
		for _, a := range g.actions {
			if a.tool != g.name && slices.Contains(names, a.tool) {
				t.Errorf("%s is listed beside %s", a.tool, g.name)
			}
			if a.tool != "fleet_instructions" && toolHandlers[a.tool] == nil {
				t.Errorf("%s has no handler", a.tool)
			}
		}
	}
}

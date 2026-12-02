package mcp

// Grouped admiral tools (ADR-242). tools/list carries one tool per group,
// whose selector argument (action, or topic for fleet_help) picks a member:
// one of the admiral's tools, which stays the one source of its text, its
// handler and every gate keyed on its name. resolve turns a group call into
// its member's call before anything else sees it, so confirmation, identity,
// extension gates, MRTR state and fleet_batch's read-only check all apply per
// action. A member's own name keeps working as a hidden alias.

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// toolGroup is one listed tool that serves several member tools.
type toolGroup struct {
	name, by, title, intro string
	actions                []groupAction
}

// groupAction is one selector value: the member tool it runs and, for a
// member with its own action argument, the action it passes.
type groupAction struct {
	value, tool, sub string
}

var toolGroups = []toolGroup{
	{name: "fleet_admiral", by: "action", title: "Admirals",
		intro: "Admirals and yourself: list them, add or close one, switch your profile, hand off to a fresh admiral, give an agent to another admiral or ask for one, or set fleet's colour theme; action picks the job.",
		actions: []groupAction{
			{"list", "fleet_admirals", ""}, {"add", "fleet_admiral_add", ""}, {"close", "fleet_admiral_close", ""},
			{"profile", "fleet_admiral_profile", ""}, {"handoff", "fleet_handoff", ""},
			{"give", "fleet_handover", ""}, {"request", "fleet_handover_request", ""},
			{"theme", "fleet_theme", ""},
		}},
	{name: "fleet_mail", by: "action", title: "Admiral mail and access",
		intro: "Mail between admirals and who may message whom; action picks the job.",
		actions: []groupAction{
			{"send", "fleet_msg_send", ""}, {"inbox", "fleet_inbox", ""}, {"access", "fleet_access", ""},
			{"request", "fleet_access_request", ""}, {"respond", "fleet_access_respond", ""}, {"revoke", "fleet_access_revoke", ""},
		}},
	{name: "fleet_repo", by: "action", title: "Repo hygiene",
		intro: "A repo's agent worktrees, fleet/ branches, files touched by other worktrees, ADR numbers and an agent's turn checkpoints and rollback; action picks the job.",
		actions: []groupAction{
			{"touching", "fleet_touching", ""}, {"worktrees", "fleet_worktrees", ""}, {"branches", "fleet_branches", ""},
			{"adr_list", "fleet_adr", "list"}, {"adr_claim", "fleet_adr", "claim"}, {"adr_release", "fleet_adr", "release"},
			{"checkpoints", "fleet_checkpoints", ""}, {"rollback", "fleet_rollback", ""},
		}},
	{name: "fleet_help", by: "topic", title: "Tool help",
		actions: []groupAction{
			{"", "fleet_help", ""}, {"changes", "fleet_changes", ""}, {"instructions", "fleet_instructions", ""},
		}},
}

func groupNamed(name string) (toolGroup, bool) {
	i := slices.IndexFunc(toolGroups, func(g toolGroup) bool { return g.name == name })
	if i < 0 {
		return toolGroup{}, false
	}
	return toolGroups[i], true
}

// groupOf is the group a member tool is listed under.
func groupOf(member string) (toolGroup, bool) {
	for _, g := range toolGroups {
		if slices.ContainsFunc(g.actions, func(a groupAction) bool { return a.tool == member && a.tool != g.name }) {
			return g, true
		}
	}
	return toolGroup{}, false
}

func (g toolGroup) values() []string {
	var out []string
	for _, a := range g.actions {
		if a.value != "" {
			out = append(out, a.value)
		}
	}
	return out
}

// resolve turns a call to a group into its member's call: the selector is
// dropped (or becomes the member's own action) and the member's required
// arguments are checked, since the group's schema can't require them. Any
// other name comes back as it is.
func resolve(name string, raw json.RawMessage) (string, json.RawMessage, error) {
	g, ok := groupNamed(name)
	if !ok {
		return name, raw, nil
	}
	m := map[string]json.RawMessage{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", nil, fmt.Errorf("bad arguments: %w", err)
		}
	}
	var sel string
	if v, ok := m[g.by]; ok {
		if err := json.Unmarshal(v, &sel); err != nil {
			return "", nil, fmt.Errorf("%s: %s must be a string", name, g.by)
		}
	}
	i := slices.IndexFunc(g.actions, func(a groupAction) bool { return a.value == sel })
	if i < 0 {
		return "", nil, fmt.Errorf("%s: %s must be one of %s", name, g.by, strings.Join(g.values(), ", "))
	}
	act := g.actions[i]
	delete(m, g.by)
	if act.sub != "" {
		m["action"] = json.RawMessage(`"` + act.sub + `"`)
	}
	if err := requireArgs(act.tool, m); err != nil {
		return "", nil, fmt.Errorf("%s %s=%s: %w", name, g.by, sel, err)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", name, err)
	}
	return act.tool, out, nil
}

// requireArgs checks the member's required arguments except confirmed,
// which its confirmation gate asks for in the words this client needs.
func requireArgs(member string, m map[string]json.RawMessage) error {
	i := slices.IndexFunc(toolDefs, func(t tool) bool { return t.Name == member })
	if i < 0 {
		return nil
	}
	req, _ := toolDefs[i].InputSchema["required"].([]string)
	for _, r := range req {
		if r == "confirmed" {
			continue
		}
		if v, ok := m[r]; !ok || string(v) == "null" || string(v) == `""` {
			return fmt.Errorf("%s is required", r)
		}
	}
	return nil
}

// collapse is defs as tools/list or fleet_help shows them: conv applied to
// each, and each group's members replaced by one grouped tool where the
// first member was.
func collapse(defs []tool, conv func(tool) tool) []tool {
	byName := map[string]tool{}
	for _, d := range defs {
		byName[d.Name] = conv(d)
	}
	var out []tool
	done := map[string]bool{}
	for _, d := range defs {
		g, ok := groupNamed(d.Name)
		if !ok {
			g, ok = groupOf(d.Name)
		}
		switch {
		case !ok:
			out = append(out, byName[d.Name])
		case !done[g.name]:
			done[g.name] = true
			out = append(out, g.def(byName))
		}
	}
	return out
}

// def is the group's tool built from its members as conv left them: the
// intro, then each action's description, and the union of their
// parameters with the selector as an enum.
func (g toolGroup) def(members map[string]tool) tool {
	var b strings.Builder
	b.WriteString(g.intro)
	more := false
	props := map[string]any{}
	descs := map[string][]string{} // parameter -> distinct descriptions, in order
	users := map[string]map[string][]string{}
	for i, a := range g.actions {
		t, ok := members[a.tool]
		if !ok {
			continue
		}
		desc, cut := strings.CutSuffix(t.Description, helpMore)
		more = more || cut
		switch {
		case i > 0 && g.actions[i-1].tool == a.tool:
			// Actions sharing a member (adr_list, adr_claim, ...) share the first one's label.
		case a.value == "":
			b.WriteString(desc)
		default:
			vals := []string{a.value}
			for _, next := range g.actions[i+1:] {
				if next.tool != a.tool {
					break
				}
				vals = append(vals, next.value)
			}
			fmt.Fprintf(&b, "\n%s=%s: %s", g.by, strings.Join(vals, ", "), desc)
		}
		mp, _ := t.InputSchema["properties"].(map[string]any)
		for _, p := range slices.Sorted(maps.Keys(mp)) {
			if a.sub != "" && p == "action" {
				continue
			}
			pm, _ := mp[p].(map[string]any)
			if _, seen := props[p]; !seen {
				props[p] = pm
				users[p] = map[string][]string{}
			}
			d, _ := pm["description"].(string)
			if !slices.Contains(descs[p], d) {
				descs[p] = append(descs[p], d)
			}
			if a.value != "" {
				users[p][d] = append(users[p][d], a.value)
			}
		}
	}
	for p, ds := range descs {
		if len(ds) < 2 {
			continue
		}
		var parts []string
		for _, d := range ds {
			parts = append(parts, fmt.Sprintf("%s (%s)", d, strings.Join(users[p][d], ", ")))
		}
		pm := maps.Clone(props[p].(map[string]any))
		pm["description"] = strings.Join(parts, "; ")
		props[p] = pm
	}
	var req []string
	if vals := g.values(); len(vals) > 0 {
		sel := map[string]any{"type": "string", "enum": vals, "description": "the job; see the description"}
		if g.actions[0].value != "" {
			req = []string{g.by}
		} else {
			sel["description"] = "leave out for tool help; see the description"
		}
		props[g.by] = sel
	}
	if more {
		b.WriteString(helpMore)
	}
	return tool{g.name, strings.TrimSpace(b.String()), obj(req, props)}
}

// A group's hints are its members' combined: read-only and idempotent only
// if every action is, destructive and open-world if any action is, so a
// client never trusts a group more than its worst action.
func init() {
	for _, g := range toolGroups {
		h := toolHints{ReadOnly: true, Idempotent: true}
		for _, a := range g.actions {
			m, ok := toolMetas[a.tool]
			if !ok || m.hints == nil { // fleet_instructions has hints; a member without any is a write
				h.ReadOnly, h.Idempotent = false, false
				continue
			}
			h.ReadOnly = h.ReadOnly && m.hints.ReadOnly
			h.Idempotent = h.Idempotent && m.hints.Idempotent
			h.Destructive = h.Destructive || m.hints.Destructive
			h.OpenWorld = h.OpenWorld || m.hints.OpenWorld
		}
		toolMetas[g.name] = toolMeta{g.title, &h}
	}
}

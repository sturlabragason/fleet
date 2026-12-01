package mcp

// Short tools/list descriptions and fleet_help (ADR-239). The long text stays
// the one source in the tool definitions; tools/list carries a short copy
// made at listing time, and fleet_help returns the long one for a tool.

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/prefs"
)

var helpToolDef = tool{"fleet_help", "The full description and every parameter's full description of one of your fleet tools (tools/list carries short ones), or with no tool a one-line index of all of them.", obj(nil, map[string]any{
	"tool": str("tool name, e.g. fleet_send; empty for the index")})}

// keepPatterns match the sentences a short description never drops: what
// tells the model to ask the user or about confirmed, prompts Enter would
// answer, the taint rules for remote or untrusted text, and what is the
// user's call.
var keepPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)confirm`),
	regexp.MustCompile(`(?i)asks? the user|in chat|without asking`),
	regexp.MustCompile(`(?i)explicit yes`),
	regexp.MustCompile(`(?i)untrusted|taint|remote|not instructions`),
	regexp.MustCompile(`(?i)Enter would answer`),
	regexp.MustCompile(`(?i)refused`),
	regexp.MustCompile(`(?i)user's (call|yes)|only when the user|the user (said|says)`),
}

// keepParams keep their full description: they carry the confirmation rule.
var keepParams = map[string]bool{"confirmed": true, "force": true, "expect": true}

const helpMore = " More: fleet_help."

func keep(s string) bool {
	return slices.ContainsFunc(keepPatterns, func(p *regexp.Regexp) bool { return p.MatchString(s) })
}

// sentenceEnd is a sentence break: ".", "?" or "!" (maybe closing a
// parenthesis) and a space; abbrevs are not one.
var (
	sentenceEnd = regexp.MustCompile(`[.?!]\)? +\S`)
	abbrevs     = []string{"e.g.", "i.e.", "etc.", "vs."}
)

// sentences splits text into sentences, each with its end mark and no
// surrounding space; joined with " " they give text back.
func sentences(text string) []string {
	var out []string
	start := 0
	for _, loc := range sentenceEnd.FindAllStringIndex(text, -1) {
		head := strings.TrimRight(text[:loc[1]-1], " )")
		if slices.ContainsFunc(abbrevs, func(a string) bool {
			return head == a || strings.HasSuffix(head, " "+a) || strings.HasSuffix(head, "("+a)
		}) {
			continue
		}
		out = append(out, strings.TrimSpace(text[start:loc[1]-1]))
		start = loc[1] - 1
	}
	if rest := strings.TrimSpace(text[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

// shortDesc is the first sentence plus every sentence keep matches.
func shortDesc(desc string) (string, bool) {
	ss := sentences(desc)
	if len(ss) <= 1 {
		return desc, false
	}
	out := []string{ss[0]}
	for _, s := range ss[1:] {
		if keep(s) {
			out = append(out, s)
		}
	}
	return strings.Join(out, " "), len(out) < len(ss)
}

// clauseEnd ends a parameter's first clause.
var clauseEnd = regexp.MustCompile(`\. |; | \(`)

func shortParam(name, desc string) (string, bool) {
	if keepParams[name] || keep(desc) {
		return desc, false
	}
	if loc := clauseEnd.FindStringIndex(desc); loc != nil {
		return desc[:loc[0]], true
	}
	return desc, false
}

// shortTool is t as tools/list carries it: short description and parameter
// descriptions, and a pointer to fleet_help when anything was cut.
func shortTool(t tool) tool {
	if t.Name == helpToolDef.Name {
		return t
	}
	desc, cut := shortDesc(t.Description)
	props, _ := t.InputSchema["properties"].(map[string]any)
	var short map[string]any
	for name, p := range props {
		pm, ok := p.(map[string]any)
		d, _ := pm["description"].(string)
		if !ok || d == "" {
			continue
		}
		sd, c := shortParam(name, d)
		if !c {
			continue
		}
		if short == nil {
			short = maps.Clone(props)
		}
		pm = maps.Clone(pm)
		pm["description"] = sd
		short[name] = pm
		cut = true
	}
	if !cut {
		return t
	}
	t.Description = desc + helpMore
	if short != nil {
		t.InputSchema = maps.Clone(t.InputSchema)
		t.InputSchema["properties"] = short
	}
	return t
}

func shortTools(defs []tool) []tool {
	out := make([]tool, len(defs))
	for i, t := range defs {
		out[i] = shortTool(t)
	}
	return out
}

// helpCall serves fleet_help: an agent gets its own tools, the admiral its
// tools as servedDefs words them for this client and [confirm].
func (s *Server) helpCall(raw json.RawMessage) (string, error) {
	if s.Agent != "" {
		return help(s.agentTools(), nil, raw)
	}
	defs, _ := s.servedDefs(prefs.Confirm("close"))
	return help(collapse(defs, func(t tool) tool { return t }), defs, raw)
}

// help answers fleet_help from defs, the full definitions this server
// lists, and aliases, the grouped tools' members (ADR-242), which it
// answers for but does not index.
func help(defs, aliases []tool, raw json.RawMessage) (string, error) {
	var a struct {
		Tool string `json:"tool"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("bad arguments: %w", err)
		}
	}
	if a.Tool == "" {
		var b strings.Builder
		for _, t := range defs {
			fmt.Fprintf(&b, "%s: %s\n", t.Name, sentences(t.Description)[0])
		}
		return b.String(), nil
	}
	all := slices.Concat(defs, aliases)
	i := slices.IndexFunc(all, func(t tool) bool { return t.Name == a.Tool })
	if i < 0 {
		return "", fmt.Errorf("no tool %q here: fleet_help without tool lists yours", a.Tool)
	}
	return helpText(all[i]), nil
}

// helpText is one tool's full description and parameters.
func helpText(t tool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", t.Name, t.Description)
	props, _ := t.InputSchema["properties"].(map[string]any)
	if len(props) == 0 {
		return b.String()
	}
	req, _ := t.InputSchema["required"].([]string)
	b.WriteString("\nParameters:\n")
	for _, name := range slices.Sorted(maps.Keys(props)) {
		pm, _ := props[name].(map[string]any)
		typ, _ := pm["type"].(string)
		if slices.Contains(req, name) {
			typ += ", required"
		}
		fmt.Fprintf(&b, "- %s (%s)", name, typ)
		if e, ok := pm["enum"]; ok {
			fmt.Fprintf(&b, " one of %v", e)
		}
		if d, _ := pm["description"].(string); d != "" {
			b.WriteString(": " + d)
		}
		b.WriteString("\n")
	}
	return b.String()
}

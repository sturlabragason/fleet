package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Request routes (ADR-120): the admiral matches a request to a route from
// the brief's index; fleet stores the routes and fills a spawn from one.

var routeToolDef = tool{"fleet_route", "Request routes: where and how a recurring kind of request runs (dir, profile, effort, skill, may, interactive, check, fallback, prompt template), kept in the user's local routes file. The brief lists them by name and trigger. list; show (name): the whole card; set (name, fields): create or change a route, e.g. when the user corrects one (\"no, that goes to X\"): save it at once with reason = the user's words; rm (name). fleet_spawn route=NAME applies a route.", obj([]string{"action"}, map[string]any{
	"action": map[string]any{"type": "string", "enum": []string{"list", "show", "set", "rm"}},
	"name":   str("route name: lowercase letters, digits, - and _"),
	"fields": map[string]any{"type": "object", "description": "for set: the fields to change, e.g. {\"dir\": \"/abs/repo\", \"triggers\": [\"check my mail\"]}; \"\" unsets one. Fields: " + strings.Join(routes.Fields, ", ") + ". triggers and may are lists; worktree and interactive are true/false; effort is light, standard or pro; fallback is a list of profiles a spawn moves to, in order, when the route's profile's account is held (limit hit, max_agents, reserve); prompt is a template where {task} stands for the spawn's prompt (without {task} it goes before it); skill adds \"Use the <skill> skill\" to the prompt."},
	"reason": str("for set: why, in the user's words (kept on the route as learned_from and in the decisions log)"),
})}

func (s *Server) route(a args) (string, error) {
	home := s.F.Home
	switch a.Action {
	case "", "list":
		rs, err := routes.Load(home)
		if err != nil {
			return "", err
		}
		if len(rs) == 0 {
			return "no routes yet: fleet_route action=set adds one", nil
		}
		return strings.TrimRight(routes.Index(rs), "\n"), nil
	case "show":
		if a.Name == "" {
			return "", fmt.Errorf("name is required")
		}
		r, err := routes.Get(home, a.Name)
		if err != nil {
			return "", err
		}
		return r.Show() + routePins(home, r.Name), nil
	case "set":
		if a.Name == "" {
			return "", fmt.Errorf("name is required")
		}
		if len(a.Fields) == 0 && strings.TrimSpace(a.Reason) == "" {
			return "", fmt.Errorf("fields is required, e.g. {\"dir\": \"/abs/repo\"}")
		}
		f, err := routeFields(a.Fields)
		if err != nil {
			return "", err
		}
		_, ch, err := routes.Set(home, a.Name, f, a.Reason, time.Now())
		if err != nil {
			return "", err
		}
		if len(ch) == 0 {
			return "route " + a.Name + ": nothing changed", nil
		}
		var parts []string
		for _, c := range ch {
			if c.Field == "prompt" {
				parts = append(parts, "prompt changed")
				continue
			}
			parts = append(parts, fmt.Sprintf("%s %s → %s", c.Field, short(c.Old), short(c.New)))
		}
		line := "route " + a.Name + ": " + strings.Join(parts, "; ")
		if r := strings.TrimSpace(a.Reason); r != "" {
			line += " (" + r + ")"
		}
		if err := supervisor.AppendNoteBy(home, s.Me(), "", oneLine(line)); err != nil {
			return "", err
		}
		return "saved " + line, nil
	case "rm":
		if a.Name == "" {
			return "", fmt.Errorf("name is required")
		}
		if err := routes.Remove(home, a.Name); err != nil {
			return "", err
		}
		return "removed route " + a.Name, supervisor.AppendNoteBy(home, s.Me(), "", "route "+a.Name+" removed")
	}
	return "", fmt.Errorf("action must be list, show, set or rm")
}

// routeFields turns JSON values into route values: strings, booleans and
// numbers as text, arrays as lists, null as unset.
func routeFields(in map[string]any) (map[string]conf.Value, error) {
	out := map[string]conf.Value{}
	for k, v := range in {
		switch x := v.(type) {
		case nil:
			out[k] = ""
		case string:
			out[k] = x
		case bool:
			out[k] = fmt.Sprint(x)
		case float64:
			out[k] = fmt.Sprint(x)
		case []any:
			l := []string{}
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("%s: want a list of strings", k)
				}
				l = append(l, s)
			}
			out[k] = l
		default:
			return nil, fmt.Errorf("%s: want a string, true/false or a list of strings", k)
		}
	}
	return out, nil
}

// applyRoute fills a fleet_spawn's unset arguments from a.Route. It returns
// the line the spawn reply ends with: the route used, or a hint to save one.
func (s *Server) applyRoute(a *args) (string, error) {
	if a.Route == "" {
		return s.routeHint(a.Dir, a.Prompt), nil
	}
	r, err := routes.Get(s.F.Home, a.Route)
	if err != nil {
		return "", err
	}
	sp := routes.Spawn{Dir: a.Dir, Profile: a.Profile, Effort: a.Effort, Model: a.Model, Check: a.Check,
		Worktree: a.Worktree, May: a.May, Prompt: a.Prompt}
	if a.interactiveSet {
		sp.Interactive = &a.Interactive
	}
	r.Fill(&sp)
	p, steered := s.F.SteerProfile(sp.Profile, sp.Fallback)
	sp.Profile = p
	a.Dir, a.Profile, a.Effort, a.Model, a.Check = sp.Dir, sp.Profile, sp.Effort, sp.Model, sp.Check
	a.Worktree, a.May, a.Prompt = sp.Worktree, sp.May, sp.Prompt
	if sp.Interactive != nil {
		a.Interactive = *sp.Interactive
	}
	hint := ""
	if n := len(supervisor.TopicPins(s.F.Home, r.Name)); n > 0 {
		hint = fmt.Sprintf(" (%d pinned for it: fleet_route show %s)", n, r.Name)
	}
	return " — route " + r.Name + steered + hint, nil
}

// routeHint ends the reply of a spawn without a route: the routes that fit
// its dir or prompt (ADR-260), else a hint to save one.
func (s *Server) routeHint(dir, prompt string) string {
	rs, err := routes.Load(s.F.Home)
	if n := routes.Suggest(rs, dir, prompt); err == nil && len(n) > 0 {
		return " — no route used, but route " + strings.Join(n, " or ") + " fits this dir or task: pass route= next time, so its profile, check, may and pins come along"
	}
	return " — no route used; if this kind of request recurs, save it with fleet_route action=set"
}

// routePins is the route's topic pins (ADR-241) for fleet_route show.
func routePins(home, name string) string {
	ps := supervisor.TopicPins(home, name)
	if len(ps) == 0 {
		return ""
	}
	return "\n\n## Pinned for " + name + "\n" + strings.Join(ps, "\n")
}

// short is a changed value for the log line: (none) when unset, cut to 60.
func short(s string) string {
	if s == "" {
		return "(none)"
	}
	if r := []rune(s); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return s
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

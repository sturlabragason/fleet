package mcp

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/schedule"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Request routes (ADR-120): the admiral matches a request to a route from
// the brief's index; fleet stores the routes and fills a spawn from one.

var routeToolDef = tool{"fleet_route", "Request routes: where and how a recurring kind of request runs (dir, profile, effort, skill, may, interactive, check, preflight, fallback, prompt template, schedule), kept in the user's local routes file. The brief lists them by name and trigger. list; show (name): the whole card; set (name, fields): create or change a route, e.g. when the user corrects one (\"no, that goes to X\"): save it at once with reason = the user's words; rm (name). fleet_spawn route=NAME applies a route.", obj([]string{"action"}, map[string]any{
	"action": map[string]any{"type": "string", "enum": []string{"list", "show", "set", "rm"}},
	"name":   str("route name: lowercase letters, digits, - and _"),
	"fields": map[string]any{"type": "object", "description": "for set: the fields to change, e.g. {\"dir\": \"/abs/repo\", \"triggers\": [\"check my mail\"]}; \"\" unsets one. Fields: " + strings.Join(routes.Fields, ", ") + ", schedule. triggers and may are lists; worktree and interactive are true/false; effort is light, standard or pro; preflight is a shell command run in the spawn's dir before every spawn through the route (e.g. a login check): a non-zero exit refuses the spawn and the reply shows its output; fallback is a list of profiles a spawn moves to, in order, when the route's profile's account is held (limit hit, max_agents, reserve, dead login); prompt is a template where {task} stands for the spawn's prompt (without {task} it goes before it); skill adds \"Use the <skill> skill\" to the prompt; schedule is a systemd calendar (\"Mon 08:00\", \"*-*-01 09:00\") the route then runs on unattended: setting it writes and starts its timer, \"\" stops and removes it, as fleet schedule add/rm do (fleet schedule ls shows next and last runs)."},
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
		ch, timer, err := s.setRoute(home, a.Name, f, a.Reason)
		if err != nil && len(ch) == 0 {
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
		line := "route " + a.Name + ": " + strings.Join(parts, "; ") + timer
		if r := strings.TrimSpace(a.Reason); r != "" {
			line += " (" + r + ")"
		}
		if err := errors.Join(err, supervisor.AppendNoteBy(home, s.Me(), "", oneLine(line))); err != nil {
			return "", fmt.Errorf("saved %s, but: %w", line, err)
		}
		return "saved " + line, nil
	case "rm":
		if a.Name == "" {
			return "", fmt.Errorf("name is required")
		}
		if r, err := routes.Get(home, a.Name); err == nil && r.Schedule != "" {
			if err := schedule.Set(s.callCtx(), home, a.Name, "", time.Now()); err != nil {
				return "", fmt.Errorf("remove the route's timer: %w", err)
			}
		}
		if err := routes.Remove(home, a.Name); err != nil {
			return "", err
		}
		return "removed route " + a.Name, supervisor.AppendNoteBy(home, s.Me(), "", "route "+a.Name+" removed")
	}
	return "", fmt.Errorf("action must be list, show, set or rm")
}

// setRoute saves fields on route n. A schedule field goes through
// schedule.Set, as fleet schedule add/rm do, so its timer is written or
// removed with it (ADR-211); "" clears it. The calendar is checked before
// anything is saved, and the timer is rewritten even when the calendar is
// unchanged, as fleet schedule add does. The string is the reply's timer note.
func (s *Server) setRoute(home, n string, f map[string]conf.Value, why string) ([]routes.Change, string, error) {
	v, hasSched := f["schedule"]
	delete(f, "schedule")
	spec, ok := v.(string)
	if hasSched && !ok {
		return nil, "", fmt.Errorf("schedule: want a calendar string, e.g. \"Mon 08:00\", or \"\" to clear it")
	}
	spec = strings.TrimSpace(spec)
	ctx := s.callCtx()
	var next time.Time
	if hasSched {
		var err error
		if next, err = schedule.Check(ctx, n, spec); err != nil {
			return nil, "", err
		}
	}
	var ch []routes.Change
	if len(f) > 0 || strings.TrimSpace(why) != "" {
		var err error
		if _, ch, err = routes.Set(home, n, f, why, time.Now()); err != nil {
			return nil, "", err
		}
	}
	if !hasSched {
		return ch, "", nil
	}
	r, err := routes.Get(home, n)
	if err != nil {
		return nil, "", err
	}
	if err := schedule.Set(ctx, home, n, spec, time.Now()); err != nil {
		return ch, "", err // the other fields are saved: the caller logs them
	}
	if r.Schedule == spec {
		return ch, "", nil
	}
	ch = append(ch, routes.Change{Field: "schedule", Old: r.Schedule, New: spec})
	if spec == "" {
		return ch, "; timer " + schedule.TimerUnit(n) + " removed", nil
	}
	return ch, "; next run " + next.Local().Format(schedule.TimeFmt) + " (timer " + schedule.TimerUnit(n) + ")", nil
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
	if err := r.CheckPreflight(s.callCtx(), sp.Dir); err != nil {
		return "", err
	}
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

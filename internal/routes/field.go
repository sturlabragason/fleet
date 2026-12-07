package routes

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

func (r *Route) set(k string, v conf.Value) error {
	if listFields[k] {
		var l []string
		switch x := v.(type) {
		case []string:
			l = x
		case string:
			if x != "" {
				l = []string{x}
			}
		default:
			return fmt.Errorf("%s: want a list of strings", k)
		}
		switch k {
		case "triggers":
			r.Triggers = l
		case "fallback":
			r.Fallback = l
		default:
			r.May = l
		}
		return nil
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("%s: want a string", k)
	}
	s = strings.TrimSpace(s)
	switch k {
	case "description":
		r.Description = s
	case "dir":
		r.Dir = s
	case "profile":
		r.Profile = s
	case "effort":
		if s != "" && s != "light" && s != "standard" && s != "pro" {
			return fmt.Errorf("effort %q: want light, standard or pro", s)
		}
		r.Effort = s
	case "model":
		r.Model = s
	case "worktree", "interactive":
		if s != "" && s != "true" && s != "false" {
			return fmt.Errorf("%s %q: want true or false", k, s)
		}
		if k == "worktree" {
			r.Worktree = s
		} else {
			r.Interactive = s
		}
	case "skill":
		r.Skill = s
	case "check":
		r.Check = s
	case "preflight":
		r.Preflight = s
	case "schedule":
		r.Schedule = s
	case "prompt":
		r.Prompt = s
	case "learned_from":
		r.LearnedFrom = s
	case "updated":
		r.Updated = s
	default:
		return fmt.Errorf("unknown route field %q (fields: %s)", k, strings.Join(Fields, ", "))
	}
	return nil
}

// show is field k as one line, "" when unset.
func (r *Route) show(k string) string {
	switch k {
	case "triggers":
		return strings.Join(r.Triggers, ", ")
	case "may":
		return strings.Join(r.May, ", ")
	case "fallback":
		return strings.Join(r.Fallback, ", ")
	}
	v, _ := r.value(k).(string)
	return v
}

func (r *Route) value(k string) conf.Value {
	switch k {
	case "description":
		return r.Description
	case "triggers":
		return r.Triggers
	case "dir":
		return r.Dir
	case "profile":
		return r.Profile
	case "effort":
		return r.Effort
	case "model":
		return r.Model
	case "worktree":
		return r.Worktree
	case "skill":
		return r.Skill
	case "may":
		return r.May
	case "fallback":
		return r.Fallback
	case "interactive":
		return r.Interactive
	case "check":
		return r.Check
	case "preflight":
		return r.Preflight
	case "schedule":
		return r.Schedule
	case "prompt":
		return r.Prompt
	case "updated":
		return r.Updated
	case "learned_from":
		return r.LearnedFrom
	}
	return r.Extra[k]
}

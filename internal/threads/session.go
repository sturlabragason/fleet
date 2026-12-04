package threads

import (
	"context"
	"strings"

	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/todo"
)

// An agent session (ADR-164) is a task +fleet +session fleet_kind:session
// fleet_agent:<name> in project fleet.<admiral>[.<leader>…].<agent>, so
// `task projects` shows the fleet as a tree with squads under their leader.
// It has no fleet_thread, fleet_queue or fleet_admiral: threads, Linked and
// Done never pick it up. It is never started, so a timewarrior hook does not
// time parallel agents as the user's own work.

// treeProject is "fleet" and the path's names, a dot in a name made "-" so
// it stays one level.
func treeProject(path ...string) string {
	p := []string{"fleet"}
	for _, n := range path {
		if n = strings.ReplaceAll(strings.TrimSpace(n), ".", "-"); n != "" {
			p = append(p, n)
		}
	}
	return strings.Join(p, ".")
}

// session is the agent's open session task, nil when it has none.
func (s *todoStore) session(ctx context.Context, agent string) (*taskcli.Task, error) {
	ts, err := s.c.Export(ctx, "+fleet", "status:pending", "fleet_kind.is:"+todo.SessionKind, "fleet_agent.is:"+agent)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		if ts[i].Agent == agent {
			return &ts[i], nil
		}
	}
	return nil, nil
}

func sessionItem(t *taskcli.Task) todo.Item {
	it := item(*t)
	it.Kind = todo.SessionKind
	return it
}

// Open files the session under its leader's session when the leader has
// one, else under fleet.<admiral>[.<leader>]; an open one is kept.
func (s *todoStore) Open(ctx context.Context, ss todo.Session) (todo.Item, error) {
	if t, err := s.session(ctx, ss.Agent); err != nil || t != nil {
		if t == nil {
			return todo.Item{}, err
		}
		return sessionItem(t), nil
	}
	project := treeProject(ss.Admiral, ss.Leader, ss.Agent)
	if ss.Leader != "" {
		lead, err := s.session(ctx, ss.Leader)
		if err != nil {
			return todo.Item{}, err
		}
		if lead != nil {
			project = lead.Project + "." + treeProject(ss.Agent)[len("fleet."):]
		}
	}
	goal := todo.OneLine(ss.Goal)
	if goal == "" {
		goal = "agent " + ss.Agent
	}
	attrs := []string{"+fleet", "+session", "fleet_kind:" + todo.SessionKind, "fleet_agent:" + ss.Agent, "project:" + project}
	if ss.Ctx != "" {
		attrs = append(attrs, "ctx:"+ss.Ctx)
	}
	u, err := s.c.Add(ctx, goal, attrs...)
	if err != nil {
		return todo.Item{}, err
	}
	var note []string
	for _, kv := range [][2]string{{"profile", ss.Profile}, {"dir", ss.Dir}} {
		if kv[1] != "" {
			note = append(note, kv[0]+" "+kv[1])
		}
	}
	if len(note) > 0 {
		if err := s.c.Annotate(ctx, u, strings.Join(note, ", ")); err != nil {
			return todo.Item{}, err
		}
	}
	t, err := s.session(ctx, ss.Agent)
	if err != nil || t == nil {
		return todo.Item{UUID: u, Description: goal, Ctx: ss.Ctx, Kind: todo.SessionKind}, err
	}
	return sessionItem(t), nil
}

func (s *todoStore) SessionOf(ctx context.Context, agent string) (todo.Item, bool, error) {
	t, err := s.session(ctx, agent)
	if err != nil || t == nil {
		return todo.Item{}, false, err
	}
	return sessionItem(t), true, nil
}

// End drops the session's dependencies on items still pending (fleet has
// handed them on), notes the outcome and completes it.
func (s *todoStore) End(ctx context.Context, agent, outcome string) error {
	t, err := s.session(ctx, agent)
	if err != nil || t == nil {
		return err
	}
	if len(t.Depends) > 0 {
		open, err := s.c.Export(ctx, append([]string{"status:pending"}, t.Depends...)...)
		if err != nil {
			return err
		}
		pending := map[string]bool{}
		for _, o := range open {
			pending[o.UUID] = true
		}
		var drop []string
		for _, d := range t.Depends {
			if pending[d] {
				drop = append(drop, "depends:-"+d)
			}
		}
		if err := s.c.Modify(ctx, t.UUID, drop...); err != nil {
			return err
		}
	}
	if o := todo.OneLine(outcome); o != "" {
		if err := s.c.Annotate(ctx, t.UUID, "outcome: "+o); err != nil {
			return err
		}
	}
	return s.c.Done(ctx, t.UUID)
}

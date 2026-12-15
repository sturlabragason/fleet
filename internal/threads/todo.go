package threads

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// todoStore keeps the admiral's open items and agent queues (ADR-164) as
// the task CLI tasks beside the threads: +fleet, fleet_admiral or
// fleet_queue, fleet_kind and ctx, which Linked and the cards read.
type todoStore struct {
	c   *taskcli.Client
	cfg Config
}

// OpenTodo is fleet.Extension.Todo. A missing, old or switched-off task is
// todo.ErrNone; in a test binary it is off unless FLEET_TASK is set, so no
// test writes the user's own list.
func OpenTodo() (todo.Store, error) {
	if testing.Testing() && strings.TrimSpace(os.Getenv("FLEET_TASK")) == "" {
		return nil, todo.ErrNone
	}
	c, err := taskcli.Open()
	if err != nil {
		if ce := (*companion.Error)(nil); errors.As(err, &ce) {
			return nil, fmt.Errorf("%w: %w", todo.ErrNone, err)
		}
		return nil, err
	}
	return &todoStore{c: c, cfg: load()}, nil
}

func item(t taskcli.Task) todo.Item {
	e, _ := time.Parse("20060102T150405Z", t.Entry)
	it := todo.Item{UUID: t.UUID, Description: t.Description, Entry: e, Ctx: t.Ctx, Admiral: t.Admiral, Queue: t.Queue, Kind: t.Kind, Close: t.Close, Project: t.Project}
	for _, a := range t.Annotations {
		if c, ok := contributor(a.Description); ok {
			it.Sessions = todo.Contribute(it.Sessions, c)
		}
	}
	return it
}

// A contributing session (public ADR-184) is the annotation
// "session: <name> <profile> <id>", "-" for a profile or id fleet does not
// know, so `task <id> info` shows what `fleet adopt <id>` resumes.
const sessionNote = "session:"

func contributor(note string) (todo.Contributor, bool) {
	v, ok := strings.CutPrefix(note, sessionNote)
	f := strings.Fields(v)
	if !ok || len(f) != 3 {
		return todo.Contributor{}, false
	}
	dash := func(s string) string { return strings.TrimPrefix(s, "-") }
	return todo.Contributor{Name: f[0], Profile: dash(f[1]), Session: dash(f[2])}, true
}

func sessionLine(c todo.Contributor) string {
	or := func(s string) string {
		if s = strings.Join(strings.Fields(s), "_"); s == "" {
			return "-"
		}
		return s
	}
	return strings.Join([]string{sessionNote, or(c.Name), or(c.Profile), or(c.Session)}, " ")
}

// contribute annotates the task with each of cs it does not have yet;
// have are the sessions it has.
func (s *todoStore) contribute(ctx context.Context, uuid string, have, cs []todo.Contributor) error {
	for _, c := range cs {
		next := todo.Contribute(have, c)
		if slices.Equal(next, have) {
			continue
		}
		if err := s.c.Annotate(ctx, uuid, sessionLine(c)); err != nil {
			return fmt.Errorf("task: note session %s on %.8s: %w", c.Name, uuid, err)
		}
		have = next
	}
	return nil
}

func (s *todoStore) export(ctx context.Context, filter ...string) ([]todo.Item, error) {
	ts, err := s.c.Export(ctx, append([]string{"+fleet", "status:pending"}, filter...)...)
	if err != nil {
		return nil, err
	}
	is := make([]todo.Item, 0, len(ts))
	for _, t := range ts {
		is = append(is, item(t))
	}
	slices.SortStableFunc(is, func(a, b todo.Item) int { return a.Entry.Compare(b.Entry) })
	return is, nil
}

// Add files it. An admiral item goes in its area.project (place); a queue
// item in its agent's session project, and a tweak becomes a dependency of
// the session, so the task CLI shows the session blocked until it is done.
func (s *todoStore) Add(ctx context.Context, it todo.Item) (todo.Item, error) {
	it.Description = todo.OneLine(it.Description)
	if (it.Admiral == "") == (it.Queue == "") {
		return it, errors.New("task: an item is the admiral's or one agent's queue")
	}
	var sess *taskcli.Task
	var err error
	if it.Queue != "" {
		if sess, err = s.session(ctx, it.Queue); err != nil {
			return it, err
		}
		it.Project = ""
		if sess != nil {
			it.Project = sess.Project
		}
	} else if it.Project, err = s.place(ctx, it); err != nil {
		return it, err
	}
	attrs := []string{"+fleet"}
	for _, kv := range [][2]string{{"fleet_admiral", it.Admiral}, {"fleet_queue", it.Queue}, {"fleet_kind", it.Kind}, {"ctx", it.Ctx}, {"fleet_close", it.Close}, {"project", it.Project}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0]+":"+kv[1])
		}
	}
	u, err := s.c.Add(ctx, it.Description, attrs...)
	if err != nil {
		return it, err
	}
	it.UUID, it.Entry = u, time.Now()
	if err := s.contribute(ctx, u, nil, it.Sessions); err != nil {
		return it, err
	}
	if sess != nil && todo.Tweak(it.Kind) {
		if err := s.c.Modify(ctx, sess.UUID, "depends:"+u); err != nil {
			return it, fmt.Errorf("task: session depends on %s: %w", it.ID(), err)
		}
	}
	return it, nil
}

func (s *todoStore) Admiral(ctx context.Context, name string) ([]todo.Item, error) {
	return s.export(ctx, "fleet_admiral.is:"+name)
}

func (s *todoStore) Queue(ctx context.Context, agent string) ([]todo.Item, error) {
	return s.export(ctx, "fleet_queue.is:"+agent)
}

func (s *todoStore) Queues(ctx context.Context) (map[string]int, error) {
	is, err := s.export(ctx, "fleet_queue.any:")
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for _, i := range is {
		n[i.Queue]++
	}
	return n, nil
}

// Done completes the one pending fleet item whose uuid starts with ref
// (8 characters or more), noting by among its sessions first. A ref that
// matches no pending item but one completed fleet item returns that item
// and todo.ErrClosed.
func (s *todoStore) Done(ctx context.Context, ref string, by ...todo.Contributor) (todo.Item, error) {
	it, err := s.one(ctx, ref)
	if errors.Is(err, errNoMatch) {
		if c, ok := s.completed(ctx, ref); ok {
			return c, fmt.Errorf("task [%s]: %w", c.ID(), todo.ErrClosed)
		}
	}
	if err != nil {
		return it, err
	}
	if err := s.contribute(ctx, it.UUID, it.Sessions, by); err != nil {
		return it, err
	}
	for _, c := range by {
		it.Sessions = todo.Contribute(it.Sessions, c)
	}
	return it, s.c.Done(ctx, it.UUID)
}

// Hand moves the agent's queue to the leader's session (its project, and
// its dependencies for tweaks), or with no leader to the admiral as
// followups, each in its area.project (place).
func (s *todoStore) Hand(ctx context.Context, agent, leader, admiral string) (int, error) {
	mods := []string{"fleet_queue:", "fleet_admiral:" + admiral, "fleet_kind:" + todo.Followup}
	var lead *taskcli.Task
	if leader != "" {
		var err error
		if lead, err = s.session(ctx, leader); err != nil {
			return 0, err
		}
		mods = []string{"fleet_queue:" + leader}
		if lead != nil {
			mods = append(mods, "project:"+lead.Project)
		}
	}
	is, err := s.Queue(ctx, agent)
	if err != nil {
		return 0, err
	}
	for n, i := range is {
		m := mods
		if lead == nil {
			p, err := s.place(ctx, i)
			if err != nil {
				return n, err
			}
			m = append(slices.Clip(mods), "project:"+p)
		}
		if err := s.c.Modify(ctx, i.UUID, m...); err != nil {
			return n, err
		}
		if lead != nil && todo.Tweak(i.Kind) {
			if err := s.c.Modify(ctx, lead.UUID, "depends:"+i.UUID); err != nil {
				return n, err
			}
		}
	}
	return len(is), nil
}

func (s *todoStore) Context(dir string) string { return s.cfg.ctxFor(dir) }

// Note annotates the task with uuid ref, done or not, else the one pending
// fleet item whose uuid starts with ref, else the one completed one.
func (s *todoStore) Note(ctx context.Context, ref, text string) error {
	if len(ref) == 36 {
		return s.c.Annotate(ctx, ref, text)
	}
	it, err := s.one(ctx, ref)
	if errors.Is(err, errNoMatch) {
		if c, ok := s.completed(ctx, ref); ok {
			it, err = c, nil
		}
	}
	if err != nil {
		return err
	}
	return s.c.Annotate(ctx, it.UUID, text)
}

// one is the one pending fleet item whose uuid starts with ref (8
// characters or more).
func (s *todoStore) one(ctx context.Context, ref string) (todo.Item, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if len(ref) < 8 {
		return todo.Item{}, fmt.Errorf("task: %q is not a task id (the 8 characters in [ ])", ref)
	}
	is, err := s.export(ctx, "(", "fleet_admiral.any:", "or", "fleet_queue.any:", ")")
	if err != nil {
		return todo.Item{}, err
	}
	var hit []todo.Item
	for _, i := range is {
		if strings.HasPrefix(i.UUID, ref) {
			hit = append(hit, i)
		}
	}
	if len(hit) == 0 {
		return todo.Item{}, fmt.Errorf("task: %w %q", errNoMatch, ref)
	}
	if len(hit) != 1 {
		return todo.Item{}, fmt.Errorf("task: %d open fleet items match %q", len(hit), ref)
	}
	return hit[0], nil
}

var errNoMatch = errors.New("no open fleet item matches")

// uuidRefRe is a uuid prefix, the only kind of ref the task CLI takes as an
// id filter rather than a description search.
var uuidRefRe = regexp.MustCompile(`^[0-9a-f][0-9a-f-]{7,35}$`)

// completed is the one completed fleet item whose uuid starts with ref.
func (s *todoStore) completed(ctx context.Context, ref string) (todo.Item, bool) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if !uuidRefRe.MatchString(ref) {
		return todo.Item{}, false
	}
	ts, err := s.c.Export(ctx, "+fleet", "status:completed", ref)
	if err != nil {
		return todo.Item{}, false // the caller's "no open item" error stands
	}
	var hit []todo.Item
	for _, t := range ts {
		if strings.HasPrefix(t.UUID, ref) {
			hit = append(hit, item(t))
		}
	}
	if len(hit) != 1 {
		return todo.Item{}, false
	}
	return hit[0], true
}

func (s *todoStore) Tagged(ctx context.Context, tag string) ([]todo.Item, error) {
	ts, err := s.c.Export(ctx, "+"+strings.TrimPrefix(tag, "+"), "status:pending")
	if err != nil {
		return nil, err
	}
	is := make([]todo.Item, 0, len(ts))
	for _, t := range ts {
		is = append(is, item(t))
	}
	return is, nil
}

// place is an admiral item's project in the user's area → project → task
// tree: area is its ctx ("inbox" without one), project the area's open
// project sharing the most words with its text and sessions, else
// <area>.inbox. A Project already in area.project form is kept.
func (s *todoStore) place(ctx context.Context, it todo.Item) (string, error) {
	if a, p, ok := strings.Cut(it.Project, "."); ok && a != "" && p != "" && a != "fleet" {
		return it.Project, nil
	}
	area := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(it.Ctx)), ".", "-")
	if area == "" || area == "fleet" {
		area = todolist.Inbox
	}
	ts, err := s.c.Export(ctx, "status:pending", "project:"+area)
	if err != nil {
		return "", fmt.Errorf("task: projects of %s: %w", area, err)
	}
	var names []string
	for _, t := range ts {
		if p, ok := strings.CutPrefix(t.Project, area+"."); ok && p != "" && !slices.Contains(names, p) {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	hint := []string{it.Description}
	for _, c := range it.Sessions {
		hint = append(hint, c.Name)
	}
	if b := todolist.Best(strings.Join(hint, " "), names); b >= 0 {
		return area + "." + names[b], nil
	}
	return area + "." + todolist.Inbox, nil
}

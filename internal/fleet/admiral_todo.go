package fleet

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// AddItem records one of admiral's open items (ADR-164), for fleet_note
// open= and the `fleet note --open` CLI. Its context is ctx, else the one
// the agent's dir maps to, else the configured default. An open item that
// says the same (todo.Same) is returned instead of a new one. ok is false
// without a store.
func (f *Fleet) AddItem(admiral, kind, text, agent, ctx string, closeWhen ...string) (it todo.Item, ok bool, err error) {
	dir := ""
	if ctx == "" {
		if ag, found := f.Store.Load().Agents[agent]; found {
			dir = WorkDir(ag)
		}
	}
	ok, err = TodoDo(func(c context.Context, st todo.Store) error {
		pinned := ""
		if len(closeWhen) > 0 && closeWhen[0] != "" {
			var err error
			if pinned, err = pinClose(c, closeWhen[0]); err != nil {
				return err
			}
		}
		var err error
		if ctx == "" {
			ctx = st.Context(dir)
		}
		want := todo.Item{Admiral: admiral, Kind: kind, Ctx: ctx, Description: text, Sessions: f.sessions(admiral, agent)}
		want.Close = pinned
		open, err := st.Admiral(c, admiral)
		if err != nil {
			return fmt.Errorf("open items of %s: %w", admiral, err)
		}
		for _, o := range open {
			if todo.Same(o, want) {
				it = o // filing it again only made duplicates (ADR-188)
				return nil
			}
		}
		it, err = st.Add(c, want)
		return err
	})
	return it, ok, err
}

// DoneItem completes the open item ref (fleet_note done=, `fleet note
// --done`) and logs a "done" note from admiral, with text as the outcome.
func (f *Fleet) DoneItem(admiral, agent, ref, text string) (todo.Item, error) {
	it, _, err := f.doneItem(admiral, agent, ref, text)
	return it, err
}

// doneItem is DoneItem that also says when the item was closed already
// (fleet archived it when the agent it names reported done, ADR-266, or a
// second close came in): the done note is logged all the same, and
// already is why it closed earlier, else "".
func (f *Fleet) doneItem(admiral, agent, ref, text string) (it todo.Item, already string, err error) {
	ok, err := TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		it, err = st.Done(c, ref, f.sessions(admiral, agent)...)
		return err
	})
	if errors.Is(err, todo.ErrClosed) {
		already, err = f.archivedWhy(it.UUID), nil
	}
	if err != nil {
		return it, "", err
	}
	if !ok {
		return it, "", errors.New("done= needs a todo store, which this build does not have")
	}
	line := "done " + it.Line()
	if already != "" {
		line += " (already closed: " + already + ")"
	}
	if t := strings.TrimSpace(text); t != "" {
		line += " -- " + t
	}
	return it, already, supervisor.AppendNoteBy(f.Home, admiral, agent, line)
}

// archivedWhy is the archive log's reason for the item with uuid, else
// "closed earlier".
func (f *Fleet) archivedWhy(uuid string) string {
	recs, err := todo.ArchivedItems(f.ArchiveFile())
	if err != nil {
		logx.For("todo").Warn("read archive log", "err", err)
	}
	for _, r := range recs {
		if r.Item.UUID == uuid && r.Reason != "" {
			return r.Reason
		}
	}
	return "closed earlier"
}

// NoteItem annotates the open item ref (8 characters or more of its id)
// with text; an agent name or page key is not an item and is refused.
func (f *Fleet) NoteItem(ref, text string) error {
	if len(ref) < 8 || strings.ContainsAny(ref, ":") {
		return fmt.Errorf("answer= needs done=<task id>, not %q", ref)
	}
	ok, err := TodoDo(func(c context.Context, st todo.Store) error { return st.Note(c, ref, text) })
	if err == nil && !ok {
		err = errors.New("answer= needs a todo store, which this build does not have")
	}
	return err
}

// ArchiveFile is the log of archived open items (ADR-241).
func (f *Fleet) ArchiveFile() string { return filepath.Join(f.Home, "todo-archive.jsonl") }

// sweepBudget bounds the store writes one sweep makes, inside todo.Do's
// timeout; what is left goes on the next one.
const sweepBudget = 3 * time.Second

// TidyItems archives admiral's items whose close condition holds, noting
// the evidence on each (ADR-308), then its stale and superseded open items
// (todo.Sweep, ADR-241), and returns the rest. A failed sweep is logged, not returned:
// the list still reads.
func (f *Fleet) TidyItems(c context.Context, st todo.Store, admiral string, open []todo.Item) []todo.Item {
	if plan := f.closePlan(c, admiral, open, time.Now()); len(plan) > 0 {
		kept, err := todo.Retire(c, st, f.ArchiveFile(), open, plan, time.Now(), sweepBudget)
		if err != nil {
			logx.For("todo").Warn("close met conditions", "admiral", admiral, "err", err)
		}
		for _, a := range plan {
			if slices.ContainsFunc(kept, func(k todo.Item) bool { return k.UUID == a.Item.UUID }) {
				continue
			}
			if err := st.Note(c, a.Item.UUID, a.Reason); err != nil {
				logx.For("todo").Warn("note close evidence", "item", a.Item.ID(), "err", err)
			}
		}
		open = kept
	}
	kept, err := todo.Sweep(c, st, f.ArchiveFile(), open, time.Now(), sweepBudget)
	if err != nil {
		logx.For("todo").Warn("archive sweep", "admiral", admiral, "err", err)
	}
	return kept
}

// closeItems archives admiral's open items about name, closed after its
// done report r (todo.About, ADR-266); any other close keeps them.
func (f *Fleet) closeItems(name, admiral string, r *board.Report) {
	if r == nil || r.State != "done" {
		return
	}
	todoDo("close items", name, func(c context.Context, st todo.Store) error {
		open, err := st.Admiral(c, admiral)
		if err != nil {
			return fmt.Errorf("open items of %s: %w", admiral, err)
		}
		_, err = todo.Retire(c, st, f.ArchiveFile(), open, todo.About(open, name, r.At), time.Now(), sweepBudget)
		return err
	})
}

// ArchivedLines are admiral's archived items, newest first, one line each.
func (f *Fleet) ArchivedLines(admiral string) ([]string, error) {
	recs, err := todo.ArchivedItems(f.ArchiveFile())
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range recs {
		if r.Item.Admiral == admiral {
			out = append(out, r.Line())
		}
	}
	return out, nil
}

// RestoreItem opens the archived item ref again as a new item and logs a
// "restored" note from admiral.
func (f *Fleet) RestoreItem(admiral, ref string) (todo.Item, error) {
	var it todo.Item
	ok, err := TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		it, err = todo.Restore(c, st, f.ArchiveFile(), ref)
		return err
	})
	if err != nil {
		return it, err
	}
	if !ok {
		return it, errors.New("restore needs a todo store, which this build does not have")
	}
	return it, supervisor.AppendNoteBy(f.Home, admiral, "", "restored "+ref+" as "+it.Line())
}

// sessions are the contributors among names (ADR-184), deduplicated; a
// name that is neither an agent nor an admiral is left out.
func (f *Fleet) sessions(names ...string) []todo.Contributor {
	var cs []todo.Contributor
	agents := f.Store.Load().Agents
	for _, n := range names {
		if a, ok := agents[n]; ok {
			cs = todo.Contribute(cs, todo.Contributor{Name: a.Name, Profile: a.Profile, Session: a.SessionID})
			continue
		}
		if n != "" && supervisor.Exists(f.Home, n) {
			s, _ := supervisor.LoadOf(f.Home, n)
			cs = todo.Contribute(cs, todo.Contributor{Name: n, Profile: s.Profile, Session: s.SessionID})
		}
	}
	return cs
}

// tickClosed ticks the lines of admiral's todo list that name id once none
// of their ids is open (ADR-344 b), so a closed task stops showing there.
func (f *Fleet) tickClosed(admiral, id string) {
	open, ok := f.OpenItems(admiral)
	if !ok || id == "" {
		return
	}
	if _, err := todolist.Tidy(todolist.AdmiralPath(f.Home, admiral), open.Has, id, true); err != nil {
		logx.For("todo").Warn("tick todo list", "err", err)
	}
}

// OpenSet is an admiral's open task ids with when each was filed.
type OpenSet map[string]time.Time

// Has reports whether id is open.
func (o OpenSet) Has(id string) bool { _, ok := o[id]; return ok }

// OpenItems is admiral's open task ids; ok is false when the build has no
// todo store or it can't be read, and nothing may be judged closed.
func (f *Fleet) OpenItems(admiral string) (OpenSet, bool) {
	open := OpenSet{}
	ok, err := TodoDo(func(c context.Context, st todo.Store) error {
		items, err := st.Admiral(c, admiral)
		for _, it := range items {
			open[it.ID()] = it.Entry
		}
		return err
	})
	if err != nil {
		logx.For("todo").Warn("read open items", "err", err)
		return nil, false
	}
	return open, ok
}

package threads

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

// taskwStore keeps threads and ideas as the task CLI tasks fleet owns
// (fleet_thread UDA): pause = +paused and a "next:" annotation, park =
// +paused +parked, both waiting (wait:someday) when fleet made them, with
// its "auto: …" note as the last annotation; let go =
// done with a "let go:" annotation; an idea = +idea with until: as its
// compost date, each recurrence a "seen:" annotation. The focus and the
// backstop's clock are not tasks: they stay in the file.
type taskwStore struct {
	c    *taskcli.Client
	file *fileStore
}

func (s *taskwStore) kind() string { return "the task CLI" }

const twStamp = "20060102T150405Z"

func twTime(s string) time.Time {
	t, _ := time.Parse(twStamp, s)
	return t
}

func (s *taskwStore) load(ctx context.Context) (*stored, error) {
	st, ferr := s.file.load(ctx)
	if ferr == nil && st.Imported.IsZero() && (len(st.Threads) > 0 || len(st.Ideas) > 0) {
		if err := s.importFile(ctx, st); err != nil {
			ferr = fmt.Errorf("import %s into the task CLI: %w", s.file.path(), err)
		}
	}
	st.Threads, st.Ideas = map[string]*record{}, nil
	ts, err := s.c.Threads(ctx)
	if err != nil {
		return st, err
	}
	for _, t := range ts {
		if has(t.Tags, "idea") {
			st.Ideas = append(st.Ideas, taskIdea(t))
			continue
		}
		r := &record{ID: t.Thread, Title: t.Description, Area: strings.TrimPrefix(t.Project, "fleet."), Agent: t.Agent, Branch: t.Branch, UUID: t.UUID, At: twTime(t.Modified), Ctx: t.Ctx}
		for _, a := range t.Annotations {
			if at := twTime(a.Entry); at.After(r.At) {
				r.At = at
			}
		}
		auto := autoNote(t)
		switch {
		case t.Status == "pending" && has(t.Tags, "paused"):
			r.State, r.Next, r.Reason = Paused, t.Next(), auto
			if has(t.Tags, "parked") {
				r.State = Parked
			}
		case t.Status == "pending" && auto != "":
			r.Next, r.Reason = resurfaceNext(t), auto // a resurface
		case t.Status == "completed":
			for _, v := range slices.Backward(t.Annotations) {
				if v, ok := strings.CutPrefix(v.Description, "let go:"); ok {
					r.State, r.Reason = LetGo, strings.TrimSpace(v)
					break
				}
			}
		}
		st.Threads[r.ID] = r
		if st.Focus == "" && t.Active() {
			st.Focus = r.ID
		}
	}
	ls, err := s.c.Linked(ctx)
	if err != nil {
		err = fmt.Errorf("%w: %w", errTasksUnread, err)
	}
	for _, t := range ls {
		if t.Thread != "" {
			continue // a thread's own task, never one of its tasks
		}
		st.Tasks = append(st.Tasks, Task{UUID: t.UUID, Text: t.Description, Kind: t.Kind, For: t.For, Queue: t.Queue, Admiral: t.Admiral, Ctx: t.Ctx, Entry: twTime(t.Entry)})
	}
	return st, errors.Join(ferr, err)
}

func (s *taskwStore) link(ctx context.Context, uuid, id string) error {
	if id != "" && safe(id) == "" {
		return fmt.Errorf("threads: bad thread id %q", id)
	}
	return s.c.Modify(ctx, uuid, "fleet_for:"+id)
}

func (s *taskwStore) closeTask(ctx context.Context, uuid string, del bool) error {
	if del {
		return s.c.Delete(ctx, uuid)
	}
	return s.c.Done(ctx, uuid)
}

// importFile moves the paused, let-go and idea records the file kept
// before the task CLI was installed into the task CLI, once. Each record is
// brought to its state, not skipped because its task exists, so an import
// cut short finishes on the next load; the file is marked imported only
// when every record made it, and keeps its copy.
func (s *taskwStore) importFile(ctx context.Context, st *stored) error {
	var errs []error
	for _, r := range st.Threads {
		if err := s.importThread(ctx, *r); err != nil {
			errs = append(errs, fmt.Errorf("thread %s: %w", r.ID, err))
		}
	}
	cfg := Load()
	for _, i := range st.Ideas {
		if err := s.importIdea(ctx, i, cfg); err != nil {
			errs = append(errs, fmt.Errorf("idea %s: %w", i.ID, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return s.file.update(ctx, func(f *stored) { f.Imported = time.Now() })
}

// importThread writes r unless its task already holds r's state.
func (s *taskwStore) importThread(ctx context.Context, r record) error {
	cur, err := s.c.Thread(ctx, r.ID)
	if err != nil {
		return err
	}
	if cur != nil {
		switch r.State {
		case Paused, Parked:
			if has(cur.Tags, "paused") && (r.Next == "" || cur.Next() == r.Next) {
				return nil
			}
		case LetGo:
			if cur.Status == "completed" {
				return nil
			}
		}
	}
	return s.putThread(ctx, r)
}

// importIdea adds i with its sightings; an archived idea is added done.
func (s *taskwStore) importIdea(ctx context.Context, i Idea, cfg Config) error {
	if err := s.putIdea(ctx, i, false, cfg); err != nil {
		return err
	}
	cur, err := s.c.Thread(ctx, i.ID)
	if err != nil || cur == nil {
		return err
	}
	for range i.Seen - taskIdea(*cur).Seen {
		if err := s.c.Annotate(ctx, cur.UUID, "seen: imported"); err != nil {
			return err
		}
	}
	if i.Archived && cur.Status == "pending" {
		return s.c.Done(ctx, cur.UUID)
	}
	return nil
}

func taskIdea(t taskcli.Task) Idea {
	i := Idea{ID: t.Thread, Text: t.Description, From: t.Agent, Area: strings.TrimPrefix(t.Project, "fleet."), First: twTime(t.Entry), Seen: 1, UUID: t.UUID}
	i.Last = i.First
	for _, a := range t.Annotations {
		if strings.HasPrefix(a.Description, "seen") {
			i.Seen++
			if at := twTime(a.Entry); at.After(i.Last) {
				i.Last = at
			}
		}
	}
	i.Archived = t.Status != "pending" && t.Status != "waiting"
	return i
}

func has(tags []string, tag string) bool {
	return slices.Contains(tags, tag)
}

// upsert brings r's task up to date and returns it.
func (s *taskwStore) upsert(ctx context.Context, r record) (*taskcli.Task, error) {
	desc := r.Title
	if desc == "" {
		desc = r.ID
	}
	t := taskcli.Task{Thread: r.ID, Description: desc, Project: project(r.Area), Tags: []string{"fleet"}, Agent: safe(r.Agent), Branch: safe(r.Branch)}
	// ctx is set once, from the thread's dir: after that the task's own
	// (the user may change it with task modify) wins over inference.
	if c := safe(r.Ctx); c != "" {
		cur, err := s.c.Thread(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if cur == nil || cur.Ctx == "" {
			t.Ctx = c
		}
	}
	if _, err := s.c.Upsert(ctx, t); err != nil {
		return nil, err
	}
	cur, err := s.c.Thread(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, errNoThread
	}
	return cur, nil
}

func (s *taskwStore) putThread(ctx context.Context, r record) error {
	cur, err := s.upsert(ctx, r)
	if err != nil {
		return err
	}
	if r.State == LetGo {
		if err := s.c.Annotate(ctx, cur.UUID, "let go: "+r.Reason); err != nil {
			return err
		}
		if cur.Status == "pending" {
			if cur.Active() {
				_ = s.c.Stop(ctx, cur.UUID)
			}
			return s.c.Done(ctx, cur.UUID)
		}
		return nil
	}
	mods := []string{"-paused", "-parked", "wait:"}
	if r.State.Resting() {
		// What fleet tidied away waits (wait:someday), so it leaves the
		// user's pending task lists; fleet's own export still reads it.
		mods[0] = "+paused"
		if r.State == Parked {
			mods[1] = "+parked"
		}
		if r.State == Parked || isAuto(r.Reason) {
			mods[2] = "wait:someday"
		}
	}
	if cur.Status != "pending" {
		mods = append(mods, "status:pending")
	}
	if err := s.c.Modify(ctx, cur.UUID, mods...); err != nil {
		return err
	}
	return s.annotate(ctx, cur.UUID, r.Next, why(r, *cur))
}

// annotate adds the next step and then the reason, each when set.
func (s *taskwStore) annotate(ctx context.Context, uuid, next, why string) error {
	if next != "" {
		if err := s.c.Annotate(ctx, uuid, "next: "+next); err != nil {
			return err
		}
	}
	if why != "" {
		return s.c.Annotate(ctx, uuid, why)
	}
	return nil
}

func isAuto(why string) bool { return strings.HasPrefix(why, "auto:") }

// autoNote is the task's last annotation when that is fleet's "auto: …"
// note (a pause, park or resurface fleet made), else "".
func autoNote(t taskcli.Task) string {
	if n := len(t.Annotations); n > 0 && isAuto(t.Annotations[n-1].Description) {
		return t.Annotations[n-1].Description
	}
	return ""
}

// resurfaceNext is the next step a resurface wrote, the next: note just
// before its auto note; an older next: is the pause's, stale now.
func resurfaceNext(t taskcli.Task) string {
	if n := len(t.Annotations); n >= 2 {
		if v, ok := strings.CutPrefix(t.Annotations[n-2].Description, "next:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// why is the note to write after r: its reason, else a plain word that
// ends cur's auto note, so a hand-made change never shows fleet's reason.
func why(r record, cur taskcli.Task) string {
	switch {
	case r.Reason != "" || autoNote(cur) == "":
		return r.Reason
	case r.State == "":
		return "reopened"
	}
	return string(r.State)
}

func (s *taskwStore) putIdea(ctx context.Context, i Idea, again bool, cfg Config) error {
	until := "until:" + i.Last.Add(cfg.Compost).Format("2006-01-02")
	cur, err := s.c.Thread(ctx, i.ID)
	if err != nil {
		return err
	}
	if cur == nil {
		uuid, err := s.c.Upsert(ctx, taskcli.Task{Thread: i.ID, Description: i.Text, Project: project(i.Area), Tags: []string{"fleet", "idea"}, Agent: safe(i.From)})
		if err != nil {
			return err
		}
		return s.c.Modify(ctx, uuid, until)
	}
	if !again {
		return nil
	}
	if err := s.c.Annotate(ctx, cur.UUID, "seen: "+i.From); err != nil {
		return err
	}
	return s.c.Modify(ctx, cur.UUID, until)
}

func (s *taskwStore) focus(ctx context.Context, r record, start, timew bool) error {
	if err := s.file.focus(ctx, r, start, timew); err != nil {
		return err
	}
	if !timew {
		return nil
	}
	if !start {
		cur, err := s.c.Thread(ctx, r.ID)
		if err != nil || cur == nil || !cur.Active() {
			return err
		}
		return s.c.Stop(ctx, cur.UUID)
	}
	// One thread in focus: stop the others' tasks first, so load does not
	// take a stale active task for the focus.
	ts, err := s.c.Threads(ctx)
	if err != nil {
		return err
	}
	for _, t := range ts {
		if t.Active() && t.Thread != r.ID {
			if err := s.c.Stop(ctx, t.UUID); err != nil {
				return err
			}
		}
	}
	cur, err := s.upsert(ctx, r)
	if err != nil || cur.Active() {
		return err
	}
	return s.c.Start(ctx, cur.UUID)
}

func (s *taskwStore) scanned(ctx context.Context, at time.Time) error {
	return s.file.scanned(ctx, at)
}

// project is the thread's area as a task CLI project: fleet.<area>.
func project(area string) string {
	if area == "" || area == "other" || area == "~" {
		return "fleet"
	}
	return "fleet." + word(area)
}

// safe is v when the task CLI can take it as one word, else "".
func safe(v string) string {
	if v != "" && word(v) == v {
		return v
	}
	return ""
}

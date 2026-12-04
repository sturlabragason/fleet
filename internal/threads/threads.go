// Package threads is fleet's threads (docs/design/threads-peer-deliver.md "Threads"):
// it derives the user's open threads of work from fleet's own records
// (the board, agent reports and their next: lines, notes, unmerged fleet/
// branches, parked agents) and from sessions outside fleet through the
// public recall package (cass), so the user never keeps a list. What
// can't be derived (park, let go, ideas, the tree) is written to
// the task CLI through internal/taskcli when it is installed, else to a small
// JSON state file. Every surface (fleet threads, fleet tree, fleet_thread,
// the brief, fleet day, the overview) reads one View.
//
// This file is the contract the surfaces build on: types and entry
// points. The other files implement it.
package threads

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// State is where a thread is. Words are neutral on purpose (proposal §4.5):
// never "overdue", "abandoned" or "failed".
type State string

const (
	Active State = "active" // a live agent works on it, or within Config.QuietAfter one idles without a done or an outside session was touched
	Quiet  State = "quiet"  // nobody is on it: its agents closed or reported done, or nothing happened for Config.QuietAfter
	Paused State = "paused" // paused with its next step: by the user, the admiral, or fleet after Config.PauseAfter with no activity
	Parked State = "parked" // paused and quiet for Config.ParkAfter: kept out of sight until new activity resurfaces it
	Done   State = "done"   // closed by itself: branch merged and last report done with no next:
	LetGo  State = "let go" // closed by the user, with a one-line reason; never asked about again
)

// Open reports whether a thread still counts: active, quiet, paused or
// parked.
func (s State) Open() bool { return s == Active || s == Quiet || s.Resting() }

// Resting reports whether a thread is paused or parked: open, with its next
// step kept, until new activity resurfaces it.
func (s State) Resting() bool { return s == Paused || s == Parked }

// Evidence is one record a thread was derived from.
type Evidence struct {
	Kind string    `json:"kind"` // agent, report, branch, parked, session, note
	Ref  string    `json:"ref"`  // agent name, report id, repo:branch, session path
	At   time.Time `json:"at"`
	Text string    `json:"text,omitempty"` // one line
}

// Thread is one line of work that outlives any agent or session.
type Thread struct {
	ID        string        `json:"id"` // stable across runs; one word (taskcli's fleet_thread)
	Title     string        `json:"title"`
	Area      string        `json:"area"`              // recall.Area of Dir: the repo
	Dir       string        `json:"dir,omitempty"`     // where to resume
	Branch    string        `json:"branch,omitempty"`  // fleet/<name> when there is one
	Agents    []string      `json:"agents,omitempty"`  // fleet agents that worked on it, newest first
	Live      string        `json:"live,omitempty"`    // an agent on the board now
	Parked    bool          `json:"parked,omitempty"`  // Live is parked
	Working   bool          `json:"working,omitempty"` // Live is working on it now
	Session   string        `json:"session,omitempty"`
	State     State         `json:"state"`
	Stopped   string        `json:"stopped,omitempty"`    // where it stopped: the last report's headline
	LastState string        `json:"last_state,omitempty"` // that report's state: done, blocked, question, progress
	Links     []string      `json:"links,omitempty"`      // URLs its reports name, newest first
	Next      string        `json:"next,omitempty"`       // the resumption cue: next: line or a parked note
	Reason    string        `json:"reason,omitempty"`     // why it was let go, or what fleet did to it ("auto: …")
	Touched   time.Time     `json:"touched"`              // last evidence
	Started   time.Time     `json:"started"`              // first evidence
	Today     time.Duration `json:"today_ns,omitempty"`   // time on it today (timewarrior), 0 when unknown
	Resume    string        `json:"resume,omitempty"`     // one command: fleet wake X, fleet adopt <id>, fleet spawn --dir D
	UUID      string        `json:"uuid,omitempty"`       // the task CLI uuid when stored
	Ctx       string        `json:"ctx,omitempty"`        // the user's context (ADR-164): stored, else from its dir
	Tasks     []Task        `json:"tasks,omitempty"`      // pending admiral tasks and queue items on it, most urgent first
	Parent    string        `json:"parent,omitempty"`     // tree: parent thread id
	Related   []string      `json:"related,omitempty"`    // thread ids
	Evidence  []Evidence    `json:"evidence,omitempty"`

	// derivation scratch, not part of the view's JSON
	last     report    // the latest report
	repo     string    // the main checkout Branch lives in
	unmerged bool      // Branch is an unmerged fleet/* branch
	outside  bool      // sessions outside fleet, no agent
	sessAt   time.Time // newest session of an outside thread
	since    time.Time // when it was paused in the store
	stored   State     // the store's state for it ("" when none)
	mark     time.Time // when the store last wrote it (zero when never or let go)
}

// Task is a pending the task CLI task on a thread (ADR-164): an admiral's
// promise, ask, request or follow-up linked with fleet_for, or an item in
// the queue of the thread's agent (fleet_queue).
type Task struct {
	UUID    string    `json:"uuid"`
	Text    string    `json:"text"`
	Kind    string    `json:"kind,omitempty"`    // fleet_kind: promise, ask, request, followup, queued, next
	For     string    `json:"for,omitempty"`     // the thread it is linked to
	Queue   string    `json:"queue,omitempty"`   // the agent whose queue holds it
	Admiral string    `json:"admiral,omitempty"` // the admiral that owns it
	Ctx     string    `json:"ctx,omitempty"`
	Entry   time.Time `json:"entry"`
}

// Idea is something worth doing that nobody committed to: a follow-up, a
// "we should", an admiral capture. Ideas compost (proposal §4.4): one
// seen Config.Promote times rises, one untouched for Config.Compost goes
// to the archive that fleet recall still finds. Nothing is deleted.
type Idea struct {
	ID       string    `json:"id"`
	Text     string    `json:"text"`
	From     string    `json:"from"` // agent name, admiral, popup, session
	Area     string    `json:"area,omitempty"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	Seen     int       `json:"seen"`
	Promoted bool      `json:"promoted,omitempty"`
	Archived bool      `json:"archived,omitempty"`
	UUID     string    `json:"uuid,omitempty"`
}

// View is everything a surface shows, from one Snapshot.
type View struct {
	Now     time.Time `json:"now"`
	Threads []Thread  `json:"threads"` // open first, most recently touched first
	Ideas   []Idea    `json:"ideas"`   // not archived, promoted first
	Active  int       `json:"active"`
	Quiet   int       `json:"quiet"`
	Paused  int       `json:"paused"`
	Parked  int       `json:"parked"`
	Store   string    `json:"store"`           // "the task CLI" or "file"
	Notes   []string  `json:"notes,omitempty"` // a source that failed or is off, one line each
	Focus   string    `json:"focus,omitempty"` // the started thread's id
}

// Config is [ext.threads] in config.toml; zero fields take the defaults.
type Config struct {
	QuietAfter time.Duration // active -> quiet (48h)
	PauseAfter time.Duration // fleet pauses an open thread nobody is on after this long with no activity (24h)
	ParkAfter  time.Duration // and parks it after this long (168h)
	Cards      int           // most cards per surface (3)
	Compost    time.Duration // ideas untouched this long are archived (720h)
	Promote    int           // an idea seen this often is promoted (3)
	IdleReturn time.Duration // overview: a card on the first key after this long with no input (0, off)
	Hyperfocus time.Duration // one thread this long while others wait on the user (0: off)
	Timew      bool          // Start/Stop start and stop the thread's the task CLI task, which drives timewarrior (false)
	Days       int           // how far back derivation reads (14)
	Header     bool          // "N active · M quiet" in the overview header (true)
	Page       bool          // the overview keeps the threads page published and applies its Send (false)
	// Contexts map a dir to the user's context ([integrations.task.contexts]
	// name = "dir, dir"; [integrations.task] context is the default). The
	// names are the user's; fleet ships none.
	Contexts   map[string][]string
	CtxDefault string
}

// Snapshot gathers every source under home, derives the threads, applies
// the store's state and returns the View. A failing source becomes a Note;
// Snapshot itself fails only when nothing can be read. It never runs an
// indexer and returns by ctx's deadline.
func Snapshot(ctx context.Context, home string, now time.Time) (View, error) {
	return snapshot(ctx, home, now, Load(), openStore(home), persist)
}

// persist lets Snapshot write what the phrase backstop finds; a read-only
// run (the validation test) turns it off.
var persist = true

// clock is time.Now; tests swap it.
var clock = time.Now

func snapshot(ctx context.Context, home string, now time.Time, cfg Config, s store, write bool) (View, error) {
	cfg = cfg.withDefaults()
	since := now.Add(-time.Duration(cfg.Days) * 24 * time.Hour)
	st, err := s.load(ctx)
	var notes []string
	if err != nil {
		notes = append(notes, s.kind()+" store: "+firstLine(err.Error()))
	}
	if st == nil {
		st = &stored{}
	}
	in := gather(ctx, home, since, now)
	if write && now.Sub(st.ScanAt) >= phraseEvery && ctx.Err() == nil {
		after := st.ScanAt
		if after.IsZero() {
			after = now.Add(-24 * time.Hour)
		}
		c, cancel := context.WithTimeout(ctx, sourceTimeout)
		found := phraseIdeas(c, home, after, now)
		cancel()
		for _, i := range found {
			if ni, again, err := capture(ctx, s, st, i, cfg); err == nil {
				if !again {
					st.Ideas = append(st.Ideas, ni)
				}
			}
		}
		_ = s.scanned(ctx, now)
	}
	in.Problems = append(notes, in.Problems...)
	v := derive(in, st, cfg, now)
	v.Store = s.kind()
	// Nothing could be read: no fleet home (reports fail only then) and no
	// sessions, and nothing stored. An empty fleet is not an error.
	if in.Failed["reports"] && in.Failed["sessions"] && len(st.Threads) == 0 {
		return v, fmt.Errorf("threads: nothing could be read: %s", strings.Join(in.Problems, "; "))
	}
	return v, nil
}

// capture stores i, or counts a recurrence when an idea with the same
// words is stored already. It returns the idea as stored.
func capture(ctx context.Context, s store, st *stored, i Idea, cfg Config) (Idea, bool, error) {
	k := ideaKey(i.Text)
	if k == "" {
		return i, false, errors.New("threads: an idea needs words")
	}
	i.ID = ideaID(k)
	for j := range st.Ideas {
		if ideaKey(st.Ideas[j].Text) == k {
			cur := &st.Ideas[j]
			cur.Seen++
			cur.Last = i.Last
			cur.Archived = false
			i.ID = cur.ID
			err := s.putIdea(ctx, Idea{ID: cur.ID, Text: cur.Text, From: i.From, Area: cur.Area, Last: i.Last}, true, cfg)
			return *cur, true, err
		}
	}
	return i, false, s.putIdea(ctx, i, false, cfg)
}

// Find is the thread whose id is q, else the one whose title or branch
// contains q case-insensitively (the first, open ones first).
func (v View) Find(q string) (Thread, bool) {
	q = strings.TrimSpace(q)
	if q == "" {
		return Thread{}, false
	}
	for _, t := range v.Threads {
		if t.ID == q {
			return t, true
		}
	}
	lq := strings.ToLower(q)
	for _, t := range v.Threads {
		if strings.Contains(strings.ToLower(t.Title), lq) || t.Branch != "" && strings.Contains(strings.ToLower(t.Branch), lq) {
			return t, true
		}
	}
	return Thread{}, false
}

// LeftOff is "where you left off": at most n open threads, most recently
// paused or touched first, leaving out ones a live agent is working on
// (the board shows those).
func (v View) LeftOff(n int) []Thread {
	var out []Thread
	for _, t := range v.Threads {
		if t.State.Open() && t.State != Parked && (t.Live == "" || t.Parked) {
			out = append(out, t)
		}
	}
	at := func(t Thread) time.Time { return latest(t.Touched, t.since) }
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]).After(at(out[j])) })
	return head(out, n)
}

// InCtx is the view with only the threads in the user's context c.
func (v View) InCtx(c string) View {
	var ts []Thread
	for _, t := range v.Threads {
		if t.Ctx == c {
			ts = append(ts, t)
		}
	}
	v.Threads = ts
	v.count()
	return v
}

// count sets the view's per-state counts from its threads.
func (v *View) count() {
	v.Active, v.Quiet, v.Paused, v.Parked = 0, 0, 0, 0
	for _, t := range v.Threads {
		switch t.State {
		case Active:
			v.Active++
		case Quiet:
			v.Quiet++
		case Paused:
			v.Paused++
		case Parked:
			v.Parked++
		}
	}
}

// QuietOnes are at most n quiet threads, oldest first.
func (v View) QuietOnes(n int) []Thread {
	var out []Thread
	for _, t := range v.Threads {
		if t.State == Quiet {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Touched.Before(out[j].Touched) })
	return head(out, n)
}

func head(ts []Thread, n int) []Thread {
	if n >= 0 && len(ts) > n {
		return ts[:n]
	}
	return ts
}

// Card is the text card every surface shows for one thread: title, where
// it stopped, the next step, idle time and the resume command, in neutral
// words, a few short lines.
func Card(t Thread, now time.Time) string { return card(t, now) }

// Park pauses a thread with its next step. A live agent is parked by the
// caller (fleet park), not here.
func Park(ctx context.Context, home, id, next string) error {
	return put(ctx, home, id, func(r *record) { r.State, r.Next = Paused, oneLine(next, 200) })
}

// Release lets a thread go with a one-line reason (state LetGo); it is
// never surfaced again. A thread with pending tasks linked to it is not
// let go: ReleaseTasks says what happens to them.
func Release(ctx context.Context, home, id, reason string) error {
	return ReleaseTasks(ctx, home, id, reason, "")
}

// ErrLinkedTasks: a thread to let go still has pending linked tasks and
// nobody said what to do with them.
var ErrLinkedTasks = errors.New("pending tasks are linked to it")

// ReleaseTasks is Release that first settles the thread's linked pending
// tasks (fleet_for; an agent's queue items stay in its queue): tasks
// "done" completes them, "delete" deletes them, "keep" leaves them
// pending. "" refuses with ErrLinkedTasks when there are any.
func ReleaseTasks(ctx context.Context, home, id, reason, tasks string) error {
	s := openStore(home)
	if _, ok := s.(taskStore); ok {
		// A thread's linked tasks must be known before it is let go.
		if _, lerr := s.load(ctx); errors.Is(lerr, errTasksUnread) {
			return fmt.Errorf("threads: %s not let go: %w", id, lerr)
		}
	}
	r, t, err := resolve(ctx, home, s, id)
	if err != nil {
		return err
	}
	var linked []Task
	for _, k := range t.Tasks {
		if k.For == t.ID {
			linked = append(linked, k)
		}
	}
	if len(linked) > 0 {
		ts, ok := s.(taskStore)
		switch {
		case tasks == "":
			var l []string
			for _, k := range linked {
				l = append(l, k.Text)
			}
			return fmt.Errorf("%w (%s): say done, delete or keep", ErrLinkedTasks, strings.Join(l, "; "))
		case tasks != "done" && tasks != "delete" && tasks != "keep":
			return fmt.Errorf("threads: tasks must be done, delete or keep, not %q", tasks)
		case tasks != "keep" && ok:
			for _, k := range linked {
				if err := ts.closeTask(ctx, k.UUID, tasks == "delete"); err != nil {
					return err
				}
			}
		}
	}
	r.State, r.Reason = LetGo, oneLine(reason, 200)
	if err := s.putThread(ctx, r); err != nil {
		return err
	}
	// Letting go keeps the last report's next: step, as an idea.
	if t.last.Next == "" || ideaKey(t.last.Next) == "" {
		return nil
	}
	st, err := s.load(ctx)
	if err != nil && !errors.Is(err, errTasksUnread) {
		return err
	}
	from := firstAgentOf(t)
	if from == "" {
		from = "admiral"
	}
	_, _, err = capture(ctx, s, st, Idea{Text: t.last.Next, From: from, Area: t.Area, First: t.last.At, Last: clock(), Seen: 1}, Load())
	return err
}

// Link ties the task CLI task uuid (an admiral task or queue item) to
// thread id, so the thread shows it; unlink with id "".
func Link(ctx context.Context, home, uuid, id string) error {
	s := openStore(home)
	ts, ok := s.(taskStore)
	if !ok {
		return errors.New("threads: linking tasks needs the task CLI")
	}
	if id != "" {
		_, t, err := resolve(ctx, home, s, id)
		if err != nil {
			return err
		}
		id = t.ID
	}
	return ts.link(ctx, uuid, id)
}

// Resurface brings a thread back as open work with why as its next step:
// it lifts a pause or a park (fleet's follow-up pass calls it on stalled
// work, public ADR-270). A thread let go stays let go.
func Resurface(ctx context.Context, home, id, why string) error {
	s := openStore(home)
	r, t, err := resolve(ctx, home, s, id)
	if err != nil || !t.State.Open() {
		return err
	}
	r.Next, r.Reason = oneLine(why, 200), "auto: resurfaced"
	if r.Next != "" {
		r.Reason += ": " + r.Next
	}
	return s.putThread(ctx, r)
}

// Reopen undoes Park or Release.
func Reopen(ctx context.Context, home, id string) error {
	return put(ctx, home, id, func(r *record) { r.State, r.Next, r.Reason = "", "", "" })
}

func put(ctx context.Context, home, id string, fn func(*record)) error {
	s := openStore(home)
	r, _, err := resolve(ctx, home, s, id)
	if err != nil {
		return err
	}
	fn(&r)
	return s.putThread(ctx, r)
}

// resolve finds the thread for id (or a query Find accepts) and its record.
func resolve(ctx context.Context, home string, s store, id string) (record, Thread, error) {
	v, err := snapshot(ctx, home, clock(), Load(), s, false)
	if err != nil {
		return record{}, Thread{}, err
	}
	t, ok := v.Find(id)
	if !ok {
		return record{}, Thread{}, fmt.Errorf("%w: %q", errNoThread, id)
	}
	return recordOf(t, clock()), t, nil
}

// recordOf is the store record for t, written at.
func recordOf(t Thread, at time.Time) record {
	return record{ID: t.ID, Title: t.Title, Area: t.Area, Agent: firstAgentOf(t), Branch: t.Branch, At: at, UUID: t.UUID, Ctx: t.Ctx}
}

func firstAgentOf(t Thread) string {
	if len(t.Agents) > 0 {
		return t.Agents[0]
	}
	return ""
}

// AddIdea captures text into the idea inbox; the same words again count
// as a recurrence of the existing idea, not a new one.
func AddIdea(ctx context.Context, home, text, from, area string) (Idea, error) {
	text = oneLine(text, 300)
	now := clock()
	s := openStore(home)
	st, err := s.load(ctx)
	if err != nil {
		return Idea{}, err
	}
	i, _, err := capture(ctx, s, st, Idea{Text: text, From: from, Area: area, First: now, Last: now, Seen: 1}, Load())
	return i, err
}

// Start marks a thread as the one in focus (View.Focus); with
// Config.Timew it also starts its the task CLI task, which drives
// timewarrior. Stop ends it.
func Start(ctx context.Context, home, id string) error { return focus(ctx, home, id, true) }
func Stop(ctx context.Context, home, id string) error  { return focus(ctx, home, id, false) }

func focus(ctx context.Context, home, id string, start bool) error {
	s := openStore(home)
	cfg := Load()
	if !start && id == "" {
		st, err := s.load(ctx)
		if err != nil {
			return err
		}
		id = st.Focus
		if id == "" {
			return nil
		}
	}
	r, _, err := resolve(ctx, home, s, id)
	if !start && errors.Is(err, errNoThread) {
		// The focused thread left the view; stopping must still work.
		r, err = record{ID: id}, nil
	}
	if err != nil {
		return err
	}
	return s.focus(ctx, r, start, cfg.Timew)
}

// Load reads [ext.threads] with the defaults filled in.
func Load() Config { return load() }

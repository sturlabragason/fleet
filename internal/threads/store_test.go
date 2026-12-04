package threads

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/taskcli"
)

func TestFileStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := &fileStore{home: t.TempDir()}
	if st, err := f.load(ctx); err != nil || len(st.Threads) != 0 {
		t.Fatalf("empty: %v %v", st, err)
	}
	at := now.Truncate(time.Second)
	must(t, f.putThread(ctx, record{ID: "a", Title: "A", State: Paused, Next: "n", At: at}))
	must(t, f.putThread(ctx, record{ID: "b", State: LetGo, Reason: "r", At: at}))
	must(t, f.putIdea(ctx, Idea{ID: "i1", Text: "x y z", Seen: 1, Last: at}, false, Config{}))
	must(t, f.putIdea(ctx, Idea{ID: "i1", Last: at.Add(time.Hour)}, true, Config{}))
	must(t, f.focus(ctx, record{ID: "a"}, true, false))
	must(t, f.scanned(ctx, at))
	st, err := f.load(ctx)
	must(t, err)
	if r := st.Threads["a"]; r == nil || r.State != Paused || r.Next != "n" || !r.At.Equal(at) {
		t.Errorf("a: %+v", r)
	}
	if r := st.Threads["b"]; r == nil || r.State != LetGo || r.Reason != "r" {
		t.Errorf("b: %+v", r)
	}
	if len(st.Ideas) != 1 || st.Ideas[0].Seen != 2 || !st.Ideas[0].Last.Equal(at.Add(time.Hour)) {
		t.Errorf("ideas: %+v", st.Ideas)
	}
	if st.Focus != "a" || !st.ScanAt.Equal(at) {
		t.Errorf("focus %q scan %v", st.Focus, st.ScanAt)
	}
	must(t, f.putThread(ctx, record{ID: "a"}))
	must(t, f.focus(ctx, record{ID: "a"}, false, false))
	st, _ = f.load(ctx)
	if r := st.Threads["a"]; r == nil || r.State != "" || r.Next != "" || st.Focus != "" {
		t.Errorf("reopen/stop: %+v %q", st.Threads["a"], st.Focus)
	}
	// A file that does not parse is never written over.
	os.WriteFile(f.path(), []byte("{nope"), 0o644)
	if err := f.putThread(ctx, record{ID: "c", State: Paused}); err == nil {
		t.Error("wrote over a broken file")
	}
	if b, _ := os.ReadFile(f.path()); string(b) != "{nope" {
		t.Errorf("file: %s", b)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// twFake is a tiny the task CLI: it keeps tasks in memory and answers the
// calls taskcli makes, recording each one after the rc overrides.
type twFake struct {
	tasks      []taskcli.Task
	calls      []string
	failLinked bool // the linked-tasks export fails
}

var uuidN = regexp.MustCompile(`^[0-9a-f]{8}-`)

func (f *twFake) run(_ context.Context, _ string, args []string, _ companion.Opts) ([]byte, error) {
	var rest []string
	for _, a := range args {
		if !strings.HasPrefix(a, "rc.") {
			rest = append(rest, a)
		}
	}
	f.calls = append(f.calls, strings.Join(rest, " "))
	switch {
	case rest[len(rest)-1] == "export" && rest[0] == "status:pending" && f.failLinked:
		return nil, errors.New("task: filter rejected")
	case rest[len(rest)-1] == "export":
		var out []taskcli.Task
		for _, t := range f.tasks {
			if t.Status == "deleted" {
				continue
			}
			if v, ok := strings.CutPrefix(rest[0], "fleet_thread.is:"); ok && t.Thread != v {
				continue
			}
			if rest[0] == "fleet_thread.any:" && t.Thread == "" {
				continue
			}
			if rest[0] == "status:pending" && (t.Status != "pending" || t.For == "" && t.Queue == "") {
				continue
			}
			out = append(out, t)
		}
		return jsonOf(out), nil
	case rest[0] == "add":
		t := taskcli.Task{UUID: "00000000-0000-4000-8000-00000000000" + string(rune('0'+len(f.tasks))), Status: "pending", Entry: "20261114T100000Z"}
		for i, a := range rest[1:] {
			if a == "--" {
				t.Description = strings.Join(rest[i+2:], " ")
				break
			}
			apply(&t, a)
		}
		f.tasks = append(f.tasks, t)
		return []byte("Created task " + t.UUID + ".\n"), nil
	case uuidN.MatchString(rest[0]):
		t := f.find(rest[0])
		switch rest[1] {
		case "modify":
			for _, a := range rest[2:] {
				apply(t, a)
			}
		case "annotate":
			t.Annotations = append(t.Annotations, taskcli.Annotation{Entry: "20261114T120000Z", Description: strings.Join(rest[3:], " ")})
		case "done":
			t.Status = "completed"
		case "delete":
			t.Status = "deleted"
		case "start":
			t.Start = "20261114T120000Z"
		case "stop":
			t.Start = ""
		}
	}
	return nil, nil
}

func (f *twFake) find(uuid string) *taskcli.Task {
	for i := range f.tasks {
		if f.tasks[i].UUID == uuid {
			return &f.tasks[i]
		}
	}
	return &taskcli.Task{}
}

func apply(t *taskcli.Task, a string) {
	switch {
	case strings.HasPrefix(a, "+"):
		t.Tags = append(t.Tags, a[1:])
	case strings.HasPrefix(a, "-"):
		var keep []string
		for _, g := range t.Tags {
			if g != a[1:] {
				keep = append(keep, g)
			}
		}
		t.Tags = keep
	default:
		k, v, _ := strings.Cut(a, ":")
		switch k {
		case "fleet_thread":
			t.Thread = v
		case "project":
			t.Project = v
		case "fleet_agent":
			t.Agent = v
		case "fleet_branch":
			t.Branch = v
		case "fleet_for":
			t.For = v
		case "ctx":
			t.Ctx = v
		case "status":
			t.Status = v
		case "until":
			t.Until = v
		case "description":
			t.Description = v
		}
	}
}

func twStore(t *testing.T, f *twFake) {
	t.Helper()
	quiet(t, nil, nil)
	orig := companion.Runner
	companion.Runner = f.run
	t.Cleanup(func() { companion.Runner = orig })
	t.Setenv("FLEET_TASK", "/bin/sh") // any binary: the fake Runner answers
	openTaskw = taskcli.Open
}

func TestTaskwStore(t *testing.T) {
	f := &twFake{}
	twStore(t, f)
	ctx := context.Background()
	h := home(t, "/nonexistent/proj")
	s := openStore(h)
	if s.kind() != "the task CLI" {
		t.Fatalf("store: %s", s.kind())
	}
	must(t, s.putThread(ctx, record{ID: "colour-pick", Title: "Which colour?", Area: "proj", Agent: "colour-pick", State: Paused, Next: "ask the user"}))
	tk := f.tasks[0]
	if tk.Thread != "colour-pick" || tk.Project != "fleet.proj" || !has(tk.Tags, "paused") || tk.Next() != "ask the user" {
		t.Errorf("parked task: %+v", tk)
	}
	must(t, s.putThread(ctx, record{ID: "let-me-go", Title: "Prototype", State: LetGo, Reason: "not needed"}))
	must(t, s.putIdea(ctx, Idea{ID: "idea-1", Text: "add a diagram", From: "admiral", Last: now}, false, Config{Compost: 720 * time.Hour}))
	must(t, s.putIdea(ctx, Idea{ID: "idea-1", From: "session", Last: now}, true, Config{Compost: 720 * time.Hour}))
	if f.tasks[2].Until != "2026-12-14" || !has(f.tasks[2].Tags, "idea") {
		t.Errorf("idea task: %+v", f.tasks[2])
	}
	st, err := s.load(ctx)
	must(t, err)
	if r := st.Threads["colour-pick"]; r == nil || r.State != Paused || r.Next != "ask the user" || r.UUID == "" {
		t.Errorf("load paused: %+v", r)
	}
	if r := st.Threads["let-me-go"]; r == nil || r.State != LetGo || r.Reason != "not needed" {
		t.Errorf("load let go: %+v", r)
	}
	if len(st.Ideas) != 1 || st.Ideas[0].Seen != 2 || st.Ideas[0].Text != "add a diagram" {
		t.Errorf("load ideas: %+v", st.Ideas)
	}
	// The view reads the store: the paused thread keeps its note.
	v, err := snapshot(ctx, h, now, Config{}, s, false)
	must(t, err)
	if v.Store != "the task CLI" {
		t.Errorf("view store %q", v.Store)
	}
	if th, _ := v.Find("colour-pick"); th.State != Paused || th.Next != "ask the user" || th.UUID == "" {
		t.Errorf("view: %+v", th)
	}
	// Reopen clears +paused and makes a let-go task pending again.
	must(t, s.putThread(ctx, record{ID: "colour-pick", Title: "Which colour?"}))
	must(t, s.putThread(ctx, record{ID: "let-me-go", Title: "Prototype"}))
	if has(f.tasks[0].Tags, "paused") || f.tasks[1].Status != "pending" {
		t.Errorf("reopen: %+v / %+v", f.tasks[0], f.tasks[1])
	}
	// Focus with timew starts and stops the task; without it, no task call.
	n := len(f.calls)
	must(t, s.focus(ctx, record{ID: "colour-pick", Title: "Which colour?"}, true, false))
	for _, c := range f.calls[n:] {
		if strings.Contains(c, "start") {
			t.Errorf("started without timew: %s", c)
		}
	}
	must(t, s.focus(ctx, record{ID: "colour-pick", Title: "Which colour?"}, true, true))
	if !f.tasks[0].Active() {
		t.Error("not started")
	}
	must(t, s.focus(ctx, record{ID: "colour-pick", Title: "Which colour?"}, false, true))
	if f.tasks[0].Active() {
		t.Error("not stopped")
	}
}

func TestTaskwImportsFile(t *testing.T) {
	f := &twFake{}
	twStore(t, f)
	t.Setenv("FLEET_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	ctx := t.Context()
	h := t.TempDir()
	file := &fileStore{home: h}
	must(t, file.putThread(ctx, record{ID: "paused-one", Title: "Pick a colour", State: Paused, Next: "ask the user"}))
	must(t, file.putThread(ctx, record{ID: "gone-one", Title: "Prototype", State: LetGo, Reason: "not needed"}))
	must(t, file.putIdea(ctx, Idea{ID: "idea-1", Text: "add a diagram", From: "admiral", Seen: 3, Last: now}, false, Config{}))
	must(t, file.putIdea(ctx, Idea{ID: "idea-old", Text: "old one", From: "admiral", Seen: 1, Last: now, Archived: true}, false, Config{}))
	// An import cut short: the task exists but is not paused yet.
	f.tasks = append(f.tasks, taskcli.Task{UUID: "00000000-0000-4000-8000-00000000000a", Status: "pending", Thread: "paused-one", Description: "Pick a colour", Tags: []string{"fleet"}})

	s := openStore(h)
	st, err := s.load(ctx)
	must(t, err)
	if r := st.Threads["paused-one"]; r == nil || r.State != Paused || r.Next != "ask the user" {
		t.Errorf("paused: %+v", r)
	}
	if r := st.Threads["gone-one"]; r == nil || r.State != LetGo || r.Reason != "not needed" {
		t.Errorf("let go: %+v", r)
	}
	ideas := map[string]Idea{}
	for _, i := range st.Ideas {
		ideas[i.ID] = i
	}
	if i := ideas["idea-1"]; i.Seen != 3 || i.Archived {
		t.Errorf("idea-1: %+v", i)
	}
	if i := ideas["idea-old"]; !i.Archived {
		t.Errorf("idea-old: %+v", i)
	}
	fst, _ := file.load(ctx)
	if fst.Imported.IsZero() || len(fst.Threads) != 2 {
		t.Errorf("file after import: imported %v, %d threads", fst.Imported, len(fst.Threads))
	}
	// A second load imports nothing again.
	n := len(f.calls)
	_, err = s.load(ctx)
	must(t, err)
	for _, c := range f.calls[n:] {
		if !strings.Contains(c, "export") {
			t.Errorf("second load wrote: %s", c)
		}
	}
}

func TestStoreChoice(t *testing.T) {
	cases := []struct {
		name, env, want string
	}{
		{"task off", "off", "file"},
		{"task missing", "/nonexistent/task", "file"},
		{"task found", "/bin/sh", "the task CLI"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			twStore(t, &twFake{})
			t.Setenv("FLEET_TASK", c.env)
			if got := openStore(t.TempDir()).kind(); got != c.want {
				t.Errorf("store %s, want %s", got, c.want)
			}
		})
	}
}

func TestPublicWrites(t *testing.T) {
	quiet(t, nil, nil)
	ctx := context.Background()
	h := home(t, "/nonexistent/proj")
	must(t, Park(ctx, h, "colour-pick", "ask again on Monday"))
	must(t, Release(ctx, h, "export button", "done elsewhere")) // found by title
	must(t, Start(ctx, h, "colour-pick"))
	v, err := snapshot(ctx, h, now, Config{}, openStore(h), false)
	must(t, err)
	if th, _ := v.Find("colour-pick"); th.State != Paused || th.Next != "ask again on Monday" {
		t.Errorf("parked: %+v", th)
	}
	if th, _ := v.Find("branch-left"); th.State != LetGo || th.Reason != "done elsewhere" {
		t.Errorf("released: %s %q", th.State, th.Reason)
	}
	if v.Focus != "colour-pick" {
		t.Errorf("focus %q", v.Focus)
	}
	must(t, Stop(ctx, h, ""))
	must(t, Reopen(ctx, h, "branch-left"))
	v, _ = snapshot(ctx, h, now, Config{}, openStore(h), false)
	if th, _ := v.Find("branch-left"); th.State == LetGo || v.Focus != "" {
		t.Errorf("reopen %s focus %q", th.State, v.Focus)
	}
	// Letting go keeps the last next: as a stored idea, counted once
	// though let-me-go's derived next: has the same words.
	must(t, Release(ctx, h, "old-idea", "not now"))
	v, _ = snapshot(ctx, h, now, Config{}, openStore(h), false)
	st, _ := openStore(h).load(ctx)
	if len(st.Ideas) != 1 || len(v.Ideas) != 1 || v.Ideas[0].Seen != 1 || v.Ideas[0].Text != "Add an architecture diagram." {
		t.Errorf("released next: stored %+v view %+v", st.Ideas, v.Ideas)
	}
	// Stop works when the focused thread has left the view.
	must(t, openStore(h).focus(ctx, record{ID: "gone-now"}, true, false))
	must(t, Stop(ctx, h, ""))
	if st, _ := openStore(h).load(ctx); st.Focus != "" {
		t.Errorf("focus %q after stop", st.Focus)
	}
	if err := Park(ctx, h, "no such thing", "x"); err == nil {
		t.Error("parked a thread that is not there")
	}
	if _, err := os.Stat(filepath.Join(h, "threads", "state.json")); err != nil {
		t.Error(err)
	}
}

func TestAddIdeaRecurs(t *testing.T) {
	quiet(t, nil, nil)
	ctx := context.Background()
	h := t.TempDir()
	a, err := AddIdea(ctx, h, "We should cache the board read", "admiral", "fleet")
	must(t, err)
	b, err := AddIdea(ctx, h, "cache the BOARD read, we should!", "popup", "")
	must(t, err)
	c, err := AddIdea(ctx, h, "Something else entirely", "admiral", "")
	must(t, err)
	if a.ID != b.ID || b.Seen != 2 || c.ID == a.ID || c.Seen != 1 {
		t.Errorf("a %+v b %+v c %+v", a, b, c)
	}
	if _, err := AddIdea(ctx, h, "the a of", "x", ""); err == nil {
		t.Error("an idea of stop words")
	}
}

func TestIdeasPromoteCompost(t *testing.T) {
	cfg := Config{}.withDefaults()
	st := []Idea{
		{ID: "i1", Text: "cache the board", Seen: 2, First: now.Add(-48 * time.Hour), Last: now.Add(-time.Hour)},
		{ID: "i2", Text: "old idea", Seen: 1, Last: now.Add(-31 * 24 * time.Hour)},
		{ID: "i3", Text: "fresh idea", Seen: 1, Last: now.Add(-2 * time.Hour)},
	}
	fin := []report{
		{ID: "r1", Next: "The logs, ship them", At: now.Add(-30 * time.Minute)},
		{ID: "r1", Next: "ship the logs", At: now},                         // the same report again
		{ID: "r2", Next: "ship the logs", At: now.Add(-10 * time.Minute)},  // a second report
		{ID: "r3", Next: "cache the board", At: now.Add(-5 * time.Minute)}, // stored: not counted again
	}
	got := ideas(st, fin, cfg, now)
	if len(got) != 3 || got[0].Text != "The logs, ship them" || got[0].Seen != 2 {
		t.Fatalf("ideas: %+v", got)
	}
	if got[1].ID != "i1" || got[1].Seen != 2 || got[1].Promoted || got[2].ID != "i3" {
		t.Errorf("stored: %+v %+v", got[1], got[2])
	}
	st[0].Seen = 3
	if got := ideas(st, nil, cfg, now); !got[0].Promoted || got[0].ID != "i1" {
		t.Errorf("promote: %+v", got[0])
	}
}

func TestPhraseBackstop(t *testing.T) {
	quiet(t, nil, nil)
	var asked []string
	searchFn = func(_ context.Context, q string, o recall.Opts) recall.Result {
		asked = append(asked, q)
		switch q {
		case "we should":
			return recall.Result{Sessions: []recall.Hit{
				{At: now.Add(-time.Hour), Dir: "/w/shed", Text: "Done with that. We should paint the shed door! Then lunch."},
				{At: now.Add(-time.Hour), Who: "worker", Text: "we should refactor x"},               // a fleet worker's session
				{At: now.Add(-72 * time.Hour), Text: "we should do the old thing"},                   // before the last scan
				{At: now.Add(-time.Hour), Who: "admiral", Text: "ok, we should paint the shed door"}, // the same words
			}}
		case "later":
			return recall.Result{Sessions: []recall.Hit{{At: now.Add(-time.Hour), Text: "the build was later than usual"}, {At: now.Add(-time.Hour), Text: "I'll look at the gutter later."}}}
		}
		return recall.Result{}
	}
	ctx := context.Background()
	h := t.TempDir()
	s := openStore(h)
	must(t, s.scanned(ctx, now.Add(-2*time.Hour)))
	v, err := snapshot(ctx, h, now, Config{}, s, true)
	must(t, err)
	var texts []string
	for _, i := range v.Ideas {
		texts = append(texts, i.Text)
	}
	if got := strings.Join(texts, " | "); got != "We should paint the shed door | I'll look at the gutter later" && got != "I'll look at the gutter later | We should paint the shed door" {
		t.Errorf("ideas: %s", got)
	}
	if len(asked) != len(phrases) {
		t.Errorf("asked %v", asked)
	}
	// Within phraseEvery it does not run again; read-only never runs it.
	asked = nil
	snapshot(ctx, h, now.Add(10*time.Minute), Config{}, s, true)
	snapshot(ctx, h, now.Add(3*time.Hour), Config{}, s, false)
	if len(asked) != 0 {
		t.Errorf("ran again: %v", asked)
	}
}

func TestCard(t *testing.T) {
	th := Thread{Title: "Fix the API timeout", Area: "proj", State: Quiet, Stopped: "Retry added", Next: "load test it", Touched: now.Add(-74 * time.Hour), Today: 80 * time.Minute, Resume: "fleet adopt --name a s1"}
	want := "Fix the API timeout · proj\nstopped: Retry added\nnext: load test it\nquiet 3 d · 1 h 20 min today\nresume: fleet adopt --name a s1"
	if got := Card(th, now); got != want {
		t.Errorf("card:\n%s\nwant:\n%s", got, want)
	}
	th = Thread{Title: "B", State: Paused, Touched: now.Add(-2 * time.Hour)}
	if got := Card(th, now); got != "B\npaused · last touched 2 h ago" {
		t.Errorf("paused card: %q", got)
	}
	th = Thread{Title: "C", State: Active, Live: "c", Touched: now}
	if got := Card(th, now); got != "C\nc is on it" {
		t.Errorf("live card: %q", got)
	}
	for _, bad := range []string{"overdue", "abandoned", "failed"} {
		if strings.Contains(Card(Thread{Title: "x", State: LetGo, Reason: "r"}, now), bad) {
			t.Errorf("card says %s", bad)
		}
	}
}

func TestConfig(t *testing.T) {
	// wip is retired: an old config that still sets it reads without error.
	c := parseConfig(map[string]string{"wip": "6", "pause_after": "12h", "park_after": "72h", "quiet_after": "24h", "hyperfocus": "90m", "idle_return": "0", "timew": "true", "header": "false", "days": "nope", "promote": "-1"})
	if c.PauseAfter != 12*time.Hour || c.ParkAfter != 72*time.Hour || c.QuietAfter != 24*time.Hour || c.Hyperfocus != 90*time.Minute || c.IdleReturn != 0 || !c.Timew || c.Header || c.Days != 14 || c.Promote != 3 || c.Cards != 3 || c.Compost != 720*time.Hour {
		t.Errorf("config: %+v", c)
	}
	if d := parseConfig(nil); !reflect.DeepEqual(d, defaults) {
		t.Errorf("defaults: %+v", d)
	}
	if l := Load(); l.PauseAfter != 24*time.Hour || l.ParkAfter != 7*24*time.Hour || !l.Header {
		t.Errorf("load: %+v", l)
	}
}

func TestCtxFor(t *testing.T) {
	c := Config{CtxDefault: "home", Contexts: map[string][]string{"work": {"/g/work"}, "client": {"/g/work/client"}}}
	for dir, want := range map[string]string{
		"/g/work/api":           "work",
		"/g/work/client/x":      "client",
		"/g/work/client.wt/fix": "client", // a worktree of the repo
		"/g/workshop":           "home",
		"":                      "home",
	} {
		if got := c.ctxFor(dir); got != want {
			t.Errorf("ctxFor(%q) = %q, want %q", dir, got, want)
		}
	}
}

// Admiral tasks and queue items show on their thread, give it a next step
// and are settled when it is let go.
func TestThreadTasks(t *testing.T) {
	f := &twFake{}
	twStore(t, f)
	ctx := context.Background()
	h := home(t, "/nonexistent/proj")
	s := openStore(h)
	must(t, s.putThread(ctx, record{ID: "colour-pick", Title: "Which colour?", Agent: "colour-pick", State: Paused, Ctx: "work"}))
	f.tasks = append(f.tasks,
		taskcli.Task{UUID: "00000000-0000-4000-8000-0000000000a1", Status: "pending", Description: "tell the user the colour", Kind: "promise", Entry: "20261114T100000Z"},
		taskcli.Task{UUID: "00000000-0000-4000-8000-0000000000a2", Status: "pending", Description: "check contrast", Queue: "colour-pick", Kind: "queued", Entry: "20261114T110000Z"},
		taskcli.Task{UUID: "00000000-0000-4000-8000-0000000000a3", Status: "pending", Description: "other agent's", Queue: "someone", Entry: "20261114T110000Z"})
	if f.tasks[0].Ctx != "work" {
		t.Errorf("thread task ctx: %+v", f.tasks[0])
	}
	must(t, Link(ctx, h, f.tasks[1].UUID, "colour-pick"))
	if f.tasks[1].For != "colour-pick" {
		t.Fatalf("link: %+v", f.tasks[1])
	}
	v, err := snapshot(ctx, h, now, Config{}, s, false)
	must(t, err)
	th, _ := v.Find("colour-pick")
	if len(th.Tasks) != 2 || th.Tasks[0].Text != "tell the user the colour" || th.Tasks[1].Queue != "colour-pick" || th.Ctx != "work" {
		t.Errorf("tasks on thread: %+v", th)
	}
	if th.Next != "the user picks a colour" {
		t.Errorf("a report's next: lost to a task: %q", th.Next)
	}
	// A thread with no next step takes its most urgent task's.
	must(t, s.putThread(ctx, record{ID: "solo", Title: "Solo", State: Paused}))
	f.tasks[len(f.tasks)-1].Modified = now.UTC().Format(twStamp)
	f.tasks = append(f.tasks, taskcli.Task{UUID: "00000000-0000-4000-8000-0000000000a4", Status: "pending", Description: "answer the user", For: "solo", Entry: "20261114T100000Z"})
	v, err = snapshot(ctx, h, now, Config{}, s, false)
	must(t, err)
	if so, _ := v.Find("solo"); so.Next != "answer the user" {
		t.Errorf("next from tasks: %+v", so)
	}
	if len(v.InCtx("work").Threads) != 1 || v.InCtx("work").Threads[0].ID != "colour-pick" || len(v.InCtx("home").Threads) != 0 {
		t.Errorf("InCtx")
	}
	if err := Release(ctx, h, "colour-pick", "not needed"); !errors.Is(err, ErrLinkedTasks) {
		t.Fatalf("letgo with linked tasks: %v", err)
	}
	if f.tasks[0].Status != "pending" {
		t.Error("refused letgo still closed the thread")
	}
	must(t, ReleaseTasks(ctx, h, "colour-pick", "not needed", "done"))
	if f.tasks[1].Status != "completed" || f.tasks[2].Status != "pending" || f.tasks[0].Status != "completed" {
		t.Errorf("letgo done: linked %s, queued %s, thread %s", f.tasks[1].Status, f.tasks[2].Status, f.tasks[0].Status)
	}
	// Tasks that cannot be read do not count as none.
	f.failLinked = true
	if err := Release(ctx, h, "solo", "not needed"); !errors.Is(err, errTasksUnread) {
		t.Errorf("letgo with unreadable tasks: %v", err)
	}
}

func jsonOf(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

package threads

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/testenv"
	"github.com/sturlabragason/fleet/internal/todo"
)

// TestTodoLifecycle runs the admiral-items and queue store (ADR-164)
// against a real task in a temp data dir; the user's active context in
// the taskrc must not filter fleet's calls.
func TestTodoLifecycle(t *testing.T) {
	st := openTest(t)
	ctx := t.Context()
	add := func(it todo.Item) todo.Item {
		t.Helper()
		it, err := st.Add(ctx, it)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	add(todo.Item{Queue: "a1", Kind: todo.Queued, Ctx: "c1", Description: "fix the test\nsecond line"})
	add(todo.Item{Queue: "a1", Kind: todo.Next, Description: "follow-up"})
	ask := add(todo.Item{Admiral: "main", Kind: todo.Ask, Description: "which repo?"})
	if _, err := st.Add(ctx, todo.Item{Description: "nobody's"}); err == nil {
		t.Error("an item with no owner was added")
	}
	is, err := st.Queue(ctx, "a1")
	if err != nil || len(is) != 2 || !slices.ContainsFunc(is, func(i todo.Item) bool {
		return i.Description == "fix the test" && i.Ctx == "c1" && i.Kind == todo.Queued
	}) {
		t.Fatalf("queue %+v %v", is, err)
	}
	if n, _ := st.Queues(ctx); n["a1"] != 2 || len(n) != 1 {
		t.Errorf("queues %v", n)
	}
	if _, err := st.Done(ctx, is[0].ID()); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Hand(ctx, "a1", "", "main"); n != 1 || err != nil {
		t.Errorf("hand: %d %v", n, err)
	}
	mine, err := st.Admiral(ctx, "main")
	if err != nil || len(mine) != 2 || !slices.ContainsFunc(mine, func(i todo.Item) bool {
		return i.Kind == todo.Followup && i.Description == "follow-up" && i.Queue == ""
	}) {
		t.Fatalf("admiral after hand-over %+v %v", mine, err)
	}
	if _, err := st.Done(ctx, "zz"); err == nil {
		t.Error("a short ref closed something")
	}
	if it, err := st.Done(ctx, ask.ID()); err != nil || it.Description != "which repo?" {
		t.Errorf("done %+v %v", it, err)
	}
	if mine, _ := st.Admiral(ctx, "main"); len(mine) != 1 {
		t.Errorf("after done %+v", mine)
	}
	// A second close of the same id (fleet archived it first, ADR-266) is
	// the item and ErrClosed, not "0 open fleet items match".
	if it, err := st.Done(ctx, ask.ID()); !errors.Is(err, todo.ErrClosed) || it.UUID != ask.UUID {
		t.Errorf("done again %+v %v", it, err)
	}
	if err := st.Note(ctx, ask.ID(), "answer: repo x"); err != nil {
		t.Errorf("note on a closed item: %v", err)
	}
	if _, err := st.Done(ctx, "ffffffff"); err == nil || errors.Is(err, todo.ErrClosed) {
		t.Errorf("unknown id: %v", err)
	}
}

// TestTodoSessions (public ADR-184): an item's contributing sessions are
// annotations, each once, read back on the lists and added by Done.
func TestTodoSessions(t *testing.T) {
	st := openTest(t)
	ctx := t.Context()
	adm := todo.Contributor{Name: "main", Profile: "copilot", Session: "86f75789-5d05"}
	bare := todo.Contributor{Name: "w"}
	w := todo.Contributor{Name: "w", Profile: "claude", Session: "1a2b3c4d-0000"}
	ask, err := st.Add(ctx, todo.Item{Admiral: "main", Kind: todo.Ask, Description: "which repo?", Sessions: []todo.Contributor{adm, bare}})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := st.Admiral(ctx, "main")
	if err != nil || len(mine) != 1 || !slices.Equal(mine[0].Sessions, []todo.Contributor{adm, bare}) {
		t.Fatalf("listed %+v %v", mine, err)
	}
	it, err := st.Done(ctx, ask.ID(), adm, w)
	if err != nil || !slices.Equal(it.Sessions, []todo.Contributor{adm, w}) {
		t.Fatalf("done %+v %v", it, err)
	}
	ts, err := st.(*todoStore).c.Export(ctx, ask.UUID)
	if err != nil || len(ts) != 1 {
		t.Fatalf("export %+v %v", ts, err)
	}
	var notes []string
	for _, a := range ts[0].Annotations {
		notes = append(notes, a.Description)
	}
	want := []string{"session: main copilot 86f75789-5d05", "session: w - -", "session: w claude 1a2b3c4d-0000"}
	if !slices.Equal(notes, want) {
		t.Errorf("annotations %q, want %q", notes, want)
	}
}

// openTest is the store on a real task in a temp data dir.
func openTest(t *testing.T) todo.Store {
	t.Helper()
	p, err := exec.LookPath("task")
	if err != nil {
		t.Skip("task not installed")
	}
	if h := os.Getenv(testenv.HomeEnv); h != "" && strings.HasPrefix(p, h+string(os.PathSeparator)) {
		t.Skip("task is installed under the real home, which tests may not run (ADR-280)")
	}
	d := t.TempDir()
	rc := filepath.Join(d, "taskrc")
	if err := os.WriteFile(rc, []byte("uda.ctx.type=string\ncontext.c2.read=ctx:c2\ncontext.c2.write=ctx:c2\ncontext=c2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_TASK", p)
	t.Setenv("TASKDATA", filepath.Join(d, "data"))
	t.Setenv("TASKRC", rc)
	t.Setenv("FLEET_CONFIG", filepath.Join(d, "none.toml"))
	st, err := OpenTodo()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestSessionTree: sessions nest as projects fleet.<admiral>.<leader>.<agent>,
// a tweak blocks its session until done, and End hands nothing it still
// depends on to the task CLI.
func TestSessionTree(t *testing.T) {
	st := openTest(t)
	ctx := t.Context()
	lead, err := st.Open(ctx, todo.Session{Agent: "lead", Admiral: "main", Goal: "ship the squad"})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := st.Open(ctx, todo.Session{Agent: "lead", Admiral: "main"}); err != nil || again.UUID != lead.UUID {
		t.Fatalf("reopen %+v %v", again, err)
	}
	if _, err := st.Open(ctx, todo.Session{Agent: "w.1", Admiral: "main", Leader: "lead", Goal: "a piece"}); err != nil {
		t.Fatal(err)
	}
	tweak, err := st.Add(ctx, todo.Item{Queue: "w.1", Kind: todo.Steer, Description: "use a tree"})
	if err != nil {
		t.Fatal(err)
	}
	next, _ := st.Add(ctx, todo.Item{Queue: "w.1", Kind: todo.Next, Description: "later"})
	c := st.(*todoStore).c
	sess := func(agent string) *taskcli.Task {
		t.Helper()
		s, err := st.(*todoStore).session(ctx, agent)
		if err != nil || s == nil {
			t.Fatalf("session %s: %v", agent, err)
		}
		return s
	}
	w := sess("w.1")
	if w.Project != "fleet.main.lead.w-1" || !slices.Equal(w.Depends, []string{tweak.UUID}) {
		t.Fatalf("member session %+v", w)
	}
	ts, _ := c.Export(ctx, next.UUID)
	if len(ts) != 1 || ts[0].Project != w.Project {
		t.Fatalf("queue item not in the session project: %+v", ts)
	}
	if n, err := st.Hand(ctx, "w.1", "lead", "main"); n != 2 || err != nil {
		t.Fatalf("hand %d %v", n, err)
	}
	if err := st.End(ctx, "w.1", "done: shipped"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.SessionOf(ctx, "w.1"); ok {
		t.Fatal("session still open after End")
	}
	if l := sess("lead"); l.Project != "fleet.main.lead" || !slices.Equal(l.Depends, []string{tweak.UUID}) {
		t.Fatalf("leader after hand-over %+v", l)
	}
	if q, _ := st.Queue(ctx, "lead"); len(q) != 2 {
		t.Fatalf("leader queue %+v", q)
	}
}

// TestAdmiralItemsFileInTree: an admiral item and a followup handed to the
// admiral land in the user's area.project tree, not fleet.<admiral>.
func TestAdmiralItemsFileInTree(t *testing.T) {
	st := openTest(t)
	ctx := t.Context()
	c := st.(*todoStore).c
	if _, err := c.Add(ctx, "Billing demo prep", "project:acme.2-wave1-billing", "ctx:acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Add(ctx, todo.Item{Queue: "w1", Kind: todo.Next, Ctx: "acme", Description: "billing sign-in redirect"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		it   todo.Item
		want string
	}{
		{"matches an area project", todo.Item{Ctx: "acme", Description: "ask: Billing presenter sign-in"}, "acme.2-wave1-billing"},
		{"no match: area inbox", todo.Item{Ctx: "acme", Description: "ask: decide the cap"}, "acme.inbox"},
		{"no ctx: Inbox area", todo.Item{Description: "ask: something"}, "inbox.inbox"},
		{"given project kept", todo.Item{Ctx: "acme", Project: "globex.offers", Description: "ask: price"}, "globex.offers"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.it.Admiral, tc.it.Kind = "main", todo.Ask
			it, err := st.Add(ctx, tc.it)
			if err != nil {
				t.Fatal(err)
			}
			ts, err := c.Export(ctx, it.UUID)
			if err != nil || len(ts) != 1 || ts[0].Project != tc.want {
				t.Fatalf("project %+v %v, want %s", ts, err, tc.want)
			}
		})
	}
	if n, err := st.Hand(ctx, "w1", "", "main"); n != 1 || err != nil {
		t.Fatalf("hand %d %v", n, err)
	}
	mine, _ := st.Admiral(ctx, "main")
	if !slices.ContainsFunc(mine, func(i todo.Item) bool {
		return i.Description == "billing sign-in redirect" && i.Project == "acme.2-wave1-billing"
	}) {
		t.Fatalf("handed followup not in its area project: %+v", mine)
	}
}

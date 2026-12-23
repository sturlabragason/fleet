package sidepane

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

var treeTasks = []taskcli.Task{
	{UUID: "a", Project: "work.d5", Description: "code access", Status: "pending", Urgency: 5},
	{UUID: "b", Project: "work.d2", Description: "D2 flags", Status: "pending", Urgency: 4},
	{UUID: "c", Project: "work", Description: "reply page", Status: "pending", Priority: "H", Urgency: 9},
	{UUID: "d", Project: "home", Description: "wash", Status: "pending", Urgency: 1},
	{UUID: "e", Project: "old", Description: "filed", Status: "completed", End: "20261204T110000Z"},
}

// treeSession is a todos tree in an interactive session, drawn h rows high.
func treeSession(t *testing.T, h int) (*session, func() []string) {
	t.Helper()
	detect = nil
	todoTree.Lock()
	clear(todoTree.open)
	todoTree.Unlock()
	t.Cleanup(func() { todoTree.Lock(); clear(todoTree.open); todoTree.Unlock() })
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	v := View{Name: "todos", Title: "todos", Rows: func(context.Context, Req) ([]Row, error) {
		return todoTreeRows(treeTasks, now, noAgents), nil
	}}
	s := &session{ui: UI{Sel: -1}, done: make(chan string, 1), act: func(context.Context, string) (string, error) { return "", nil }}
	draw := func() []string {
		s.screen, s.page = Frame(t.Context(), v, Config{Every: time.Second}, t.TempDir(), now, 60, h, s.ui), max(h-3, 1)
		s.ui.Sel, s.ui.SelID = s.screen.Sel, s.screen.id(s.screen.Sel)
		return strings.Split(ansi.Strip(s.screen.Text), "\n")[1:]
	}
	return s, draw
}

func TestTodoTreeDraw(t *testing.T) {
	_, draw := treeSession(t, 40)
	got := strings.Join(draw(), "\n")
	want := []string{
		" ├── ▾ work ░░░░░ 0/3",
		" │   ├── ★ reply page",
		" │   ├── ▾ d5",
		" │   │   └── • code access",
		" │   └── ▾ d2",
		" │       └── • D2 flags",
		" ├── ▾ home ░░░░░ 0/1",
		" │   └── • wash",
		" └── ▸ old (1) █████ 1/1", // done-only: folded, with its count
	}
	if !strings.Contains(got, strings.Join(want, "\n")) {
		t.Errorf("tree:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// Enter folds and unfolds a project; Backspace folds it, or on a task or a
// folded project folds the parent and moves there; the fold survives a
// redraw (a refresh).
func TestTodoTreeKeys(t *testing.T) {
	s, draw := treeSession(t, 40)
	line := func(lines []string, sub string) string {
		t.Helper()
		for _, l := range lines {
			if strings.Contains(l, sub) {
				return l
			}
		}
		return ""
	}
	key := func(e event) []string { s.handle(t.Context(), e); return draw() }
	draw()
	key(event{kind: evDown})           // work
	key(event{kind: evDown})           // reply page
	key(event{kind: evDown})           // d5
	lines := key(event{kind: evEnter}) // fold d5
	if l := line(lines, "d5"); !strings.HasPrefix(l, "›") || !strings.Contains(l, "▸ d5 (1)") {
		t.Fatalf("d5 not folded and selected: %q\n%s", l, strings.Join(lines, "\n"))
	}
	if line(lines, "code access") != "" {
		t.Errorf("folded d5 still shows its task")
	}
	if lines = draw(); line(lines, "code access") != "" { // a refresh keeps it
		t.Errorf("refresh unfolded d5")
	}
	lines = key(event{kind: evEnter}) // unfold again
	if line(lines, "code access") == "" {
		t.Errorf("Enter did not unfold d5:\n%s", strings.Join(lines, "\n"))
	}
	key(event{kind: evDown}) // code access
	lines = key(event{kind: evKey, key: DelKey})
	if l := line(lines, "d5"); !strings.HasPrefix(l, "›") || !strings.Contains(l, "▸ d5") {
		t.Errorf("⌫ on a task: parent not folded and selected: %q", l)
	}
	lines = key(event{kind: evKey, key: DelKey}) // on folded d5: fold work, move there
	if l := line(lines, "work"); !strings.HasPrefix(l, "›") || !strings.Contains(l, "▸ work (3)") {
		t.Errorf("⌫ on a folded project: %q\n%s", l, strings.Join(lines, "\n"))
	}
	if line(lines, "reply page") != "" {
		t.Errorf("folded work still shows its tasks")
	}
}

// PgDn moves a page of rows and the frame scrolls to keep the selection.
func TestTodoTreePage(t *testing.T) {
	s, draw := treeSession(t, 6)
	draw()
	s.handle(t.Context(), event{kind: evPgDn})
	lines := draw()
	if !strings.Contains(strings.Join(lines, "\n"), "›") {
		t.Errorf("selection scrolled out of view:\n%s", strings.Join(lines, "\n"))
	}
	if s.ui.Sel != 3 { // from none: row 0, then 6-3 rows on
		t.Errorf("sel = %d, want 3", s.ui.Sel)
	}
}

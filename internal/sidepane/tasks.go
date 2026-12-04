package sidepane

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

// The task list view (ADR-261, pro): pending tasks matching
// [sidepanes.tasks] filter, by project, with due dates, overdue flagged.
func init() {
	Register(View{Name: "tasks", Title: "tasks", Line: "pending tasks by project, due dates, overdue flagged",
		Defaults: Config{Every: time.Minute, Filter: []string{"+tr"}}, Render: renderTasks, CheckFilter: CheckFilter})
}

// task is a pending task with its due date read.
type task struct {
	taskcli.Task
	due time.Time
}

const noProject = "(no project)"

const dueLayout = "20060102T150405Z"

func readTasks(ts []taskcli.Task) []task {
	out := make([]task, len(ts))
	for i, t := range ts {
		out[i].Task = t
		if t.Due != "" {
			// A bad due date shows as none rather than hiding the task.
			out[i].due, _ = time.Parse(dueLayout, t.Due)
		}
		if t.Project == "" {
			out[i].Project = noProject
		}
	}
	return out
}

func renderTasks(ctx context.Context, r Req) (string, error) {
	if err := CheckFilter(r.Filter); err != nil {
		return "", err
	}
	c, err := taskcli.Open()
	if err != nil {
		return "", err
	}
	ts, err := c.Export(ctx, append(slices.Clone(r.Filter), "status:pending")...)
	if err != nil {
		return "", err
	}
	return st.dim.Render("filter: "+strings.Join(r.Filter, " ")) + "\n" + tasksBody(readTasks(ts), r.Now, r.Width), nil
}

// filterWord is a task CLI filter word that cannot be a command: +tag,
// -tag, attr[.mod]:value, or a logical operator. A bare word could be
// `delete` or `modify`, and rc.* would override the data location.
var filterWord = regexp.MustCompile(`^([+-][\w.-]+|[a-z]\w*(\.[a-z]+)?:\S*|and|or|not|xor|\(|\))$`)

// CheckFilter refuses a filter with a word the task CLI could read as a
// command or an rc override.
func CheckFilter(words []string) error {
	for _, w := range words {
		if !filterWord.MatchString(w) || strings.HasPrefix(w, "rc.") || strings.HasPrefix(w, "rc:") {
			return fmt.Errorf("tasks filter word %q: use +tag, -tag, attr:value, and, or, not or parentheses", w)
		}
	}
	return nil
}

// tasksBody is the tasks view: projects by name (no project last), and in
// each the tasks by due date (none last), then urgency.
func tasksBody(ts []task, now time.Time, width int) string {
	if len(ts) == 0 {
		return st.dim.Render("no pending tasks") + "\n"
	}
	slices.SortFunc(ts, func(a, b task) int {
		if c := boolCmp(a.Project == noProject, b.Project == noProject); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		if c := boolCmp(a.due.IsZero(), b.due.IsZero()); c != 0 {
			return c
		}
		if c := a.due.Compare(b.due); c != 0 {
			return c
		}
		return cmp.Compare(b.Urgency, a.Urgency)
	})
	var b strings.Builder
	overdue := 0
	proj := ""
	for _, t := range ts {
		if t.Project != proj {
			proj = t.Project
			fmt.Fprintf(&b, "\n%s\n", st.head.Render(proj))
		}
		due, style := dueLabel(t.due, now)
		if !t.due.IsZero() && t.due.Before(now) {
			overdue++
		}
		desc := clip(t.Description, max(width-20, 10))
		fmt.Fprintf(&b, "  %4d %s %s\n", t.ID, style.Render(fmt.Sprintf("%-11s", due)), desc)
	}
	head := fmt.Sprintf("%d pending", len(ts))
	if overdue > 0 {
		head += " · " + st.err.Render(fmt.Sprintf("%d overdue", overdue))
	}
	return head + "\n" + b.String()
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// dueLabel is how a due date reads in the list and its colour: overdue in
// the error colour, today in the waiting colour.
func dueLabel(due, now time.Time) (string, style) {
	if due.IsZero() {
		return "", st.dim
	}
	d := due.In(now.Location())
	switch {
	case d.Before(now):
		return "overdue " + d.Format("2/1"), st.err
	case sameDay(d, now):
		return "today " + d.Format("15:04"), st.warn
	}
	return d.Format("Mon 2 Jan"), st.dim
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

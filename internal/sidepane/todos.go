package sidepane

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/panels"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/taskcli"
)

// TodosFilter is the default task filter of the live todos block
// (ADR-289), PROPOSED by us: the user's own tasks and the asks fleet files
// for them, leaving out fleet's own bookkeeping (promises, follow-ups,
// queues). [sidepanes.panels] todos replaces it; "off" hides the block.
const TodosFilter = "-fleet or fleet_kind:ask"

// todoRows is the most rows one project shows; the rest is a "… N more".
const todoRows = 6

// todoLive keeps the export until the task data changes, so the 1 s
// redraw stats a directory instead of running task.
var todoLive taskcli.Live

// TodosView is the live todos (ADR-289) as a tile of their own (ADR-355),
// for a side column without the panels view, drawn as a foldable tree
// (ADR-356).
const TodosView = "todos"

var todosView = View{Name: TodosView, Title: "todos", Line: "your task list as a live tree(1) by project; ⏎ and ⌫ fold, j/k and PgUp/PgDn scroll",
	Defaults: Config{Every: time.Second}, Rows: todosRows}

func todosRows(ctx context.Context, r Req) ([]Row, error) {
	agents := board.NewStore(r.Home).Load().Agents
	return todosBlock(ctx, r.Now, r.Width, func(name string) bool { _, ok := agents[name]; return ok }, todoTreeRows), nil
}

// todosBlock is the live todos (ADR-289) under the pomodoro: what
// the task CLI holds now, never a copy, drawn by draw. Nothing when the task CLI is
// missing or the block is off.
func todosBlock(ctx context.Context, now time.Time, width int, live func(string) bool, draw func([]taskcli.Task, time.Time, func(string) bool) []Row) []Row {
	filter := todosFilter()
	if filter == "off" {
		return nil
	}
	ts, err := todoLive.Load(ctx, now, todosArgs(filter)...)
	if err != nil {
		if errors.Is(err, companion.ErrMissing) || errors.Is(err, companion.ErrOff) {
			return nil
		}
		logx.For("sidepane").Warn("todos export", "err", err)
		return []Row{{Text: st.head.Render("▸ Todos") + st.dim.Render(" · task · "+clip(companion.FirstLine(err.Error()), max(width-26, 10)))}, {}}
	}
	return draw(ts, now, live)
}

// todosFilter is [sidepanes.panels] todos, else TodosFilter.
func todosFilter() string {
	d, err := conf.ParseFile(prefs.Path())
	if err != nil {
		return TodosFilter // LoadConfig reports the broken file
	}
	return cmp.Or(strings.TrimSpace(conf.Str(d["sidepanes."+PanelsView], "todos")), TodosFilter)
}

// todosArgs is the export's filter: the user's selection of pending tasks
// not waiting, and of tasks done today. fleet_kind is declared because
// fleet writes it and a filter on an undeclared attribute matches nothing.
func todosArgs(filter string) []string {
	a := []string{"rc.uda.fleet_kind.type=string", "("}
	a = append(a, strings.Fields(filter)...)
	return append(a, ")", "and", "(", "(", "status:pending", "and", "-WAITING", ")",
		"or", "(", "status:completed", "and", "end.after:today", ")", ")")
}

// todoGroup is one top-level project's tasks.
type todoGroup struct {
	name       string
	open, done []taskcli.Task
}

// todoRowsOf draws the tasks grouped by top-level project, the most urgent
// project first, each task a row whose target is its linked work
// (TodoLink), so Enter opens it, and whose keys act on the task (ADR-295).
// live says whether an agent is on the board.
func todoRowsOf(ts []taskcli.Task, now time.Time, live func(string) bool) []Row {
	gs := groupTodos(ts)
	open, done := 0, 0
	for _, g := range gs {
		open, done = open+len(g.open), done+len(g.done)
	}
	meta := fmt.Sprintf(" · task · %d open", open)
	if done > 0 {
		meta += fmt.Sprintf(" · %d done today", done)
	}
	rows := []Row{{Text: st.head.Render("▸ Todos") + st.dim.Render(meta)}}
	if next := nextTodo(gs); next != nil {
		rows = append(rows, todoRow("  "+st.warn.Bold(true).Render("✦ next ")+oneLine(next.Description), *next, live))
	}
	for _, g := range gs {
		rows = append(rows, todoGroupRows(g, now, live)...)
	}
	return append(rows, Row{Text: st.dim.Render("  ★ high  ◆ medium  ◇ low  ▶ started")},
		Row{Text: st.dim.Render("  " + TodoKeysHint)}, Row{})
}

// TodoKeysHint is the todos' key line (ADR-295).
const TodoKeysHint = "keys on a todo: ⏎ open work · d done · s start/stop · o page/URL · a spawn agent · Esc unselect"

// todoGroupRows is a project's heading with its progress, done today out
// of open plus done today, counted from the tasks on every draw, then its
// rows.
func todoGroupRows(g todoGroup, now time.Time, live func(string) bool) []Row {
	rows := []Row{{Text: "  " + st.head.Render(g.name) + " " + bar(float64(len(g.done)), float64(len(g.open)+len(g.done)), 5)}}
	under := sharedProject(g)
	shown := 0
	for _, t := range g.open {
		if shown == todoRows {
			break
		}
		rows = append(rows, todoRow("    "+todoGlyph(t)+" "+todoText(t, under)+todoDue(t, now), t, live))
		shown++
	}
	for _, t := range g.done {
		if shown == todoRows {
			break
		}
		rows = append(rows, todoRow("    "+st.ok.Render("✓")+" "+st.dim.Render(todoText(t, under)), t, live))
		shown++
	}
	if more := len(g.open) + len(g.done) - shown; more > 0 {
		rows = append(rows, Row{Text: st.dim.Render(fmt.Sprintf("    … %d more", more))})
	}
	return rows
}

// sharedProject is the project every task in g has, so no row repeats it,
// else g's name, so each row says which sub-project it is in.
func sharedProject(g todoGroup) string {
	all := append(slices.Clip(g.open), g.done...)
	if len(all) > 0 && !slices.ContainsFunc(all, func(t taskcli.Task) bool { return t.Project != all[0].Project }) {
		return all[0].Project
	}
	return g.name
}

// groupTodos splits ts by the first segment of their project, open tasks by
// urgency, projects by their most urgent open task, done-only ones last.
func groupTodos(ts []taskcli.Task) []todoGroup {
	var gs []todoGroup
	for _, t := range ts {
		name, _, _ := strings.Cut(t.Project, ".")
		name = cmp.Or(name, "(no project)")
		i := slices.IndexFunc(gs, func(g todoGroup) bool { return g.name == name })
		if i < 0 {
			gs, i = append(gs, todoGroup{name: name}), len(gs)
		}
		if t.Status == "completed" {
			gs[i].done = append(gs[i].done, t)
		} else {
			gs[i].open = append(gs[i].open, t)
		}
	}
	byUrgency := func(a, b taskcli.Task) int {
		return cmp.Or(cmp.Compare(b.Urgency, a.Urgency), cmp.Compare(a.UUID, b.UUID))
	}
	for i := range gs {
		slices.SortFunc(gs[i].open, byUrgency)
		slices.SortFunc(gs[i].done, func(a, b taskcli.Task) int { return cmp.Compare(b.End, a.End) })
	}
	slices.SortFunc(gs, func(a, b todoGroup) int {
		switch {
		case len(a.open) == 0 && len(b.open) == 0:
			return cmp.Compare(a.name, b.name)
		case len(a.open) == 0:
			return 1
		case len(b.open) == 0:
			return -1
		}
		return cmp.Or(byUrgency(a.open[0], b.open[0]), cmp.Compare(a.name, b.name))
	})
	return gs
}

// nextTodo is the most urgent open task of all, nil when none is open.
func nextTodo(gs []todoGroup) *taskcli.Task {
	if len(gs) == 0 || len(gs[0].open) == 0 {
		return nil
	}
	return &gs[0].open[0]
}

// todoGlyph marks a started task ▶ and the priority as the admiral's todos
// panel did: ★ high (focus), ◆ medium (this week), ◇ low (when it fits).
func todoGlyph(t taskcli.Task) string {
	switch {
	case t.Start != "":
		return st.ok.Bold(true).Render("▶")
	case t.Priority == "H":
		return st.warn.Render("★")
	case t.Priority == "M":
		return "◆"
	case t.Priority == "L":
		return st.dim.Render("◇")
	}
	return st.dim.Render("•")
}

// todoText is the description on one line, after the sub-project when the
// task sits below under ("tiltekt › wash").
func todoText(t taskcli.Task, under string) string {
	d := oneLine(t.Description)
	if sub, ok := strings.CutPrefix(t.Project, under+"."); ok && sub != "" {
		return st.dim.Render(oneLine(sub)+" › ") + d
	}
	return d
}

// todoDue is " · due 7 Dec", in the waiting colour once it is due today or
// overdue; "" without a due date.
func todoDue(t taskcli.Task, now time.Time) string {
	due := taskcli.Time(t.Due)
	if due.IsZero() {
		return ""
	}
	due = due.In(now.Location())
	s := " · due " + due.Format("2 Jan")
	y, m, d := now.Date()
	if due.Before(time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())) {
		return st.warn.Render(s)
	}
	return st.dim.Render(s)
}

// TodoTarget prefixes the todos' own targets (ADR-295), run by the pane's
// activator like the pomodoro's and refused in an agent's put:
// todo:<op>:<uuid> with op done, start, stop or spawn, and NoLink and NoPage
// for a todo with nothing to open.
const TodoTarget = "todo:"

// NoLink is the target of a todo with no linked work: Enter says so, and the
// row draws no ↗.
const NoLink = TodoTarget + "none"

// NoPage is what o does on a todo with no page or URL.
const NoPage = TodoTarget + "nopage"

// Closed is what d and s do on a todo done today, so neither falls through
// to the pomodoro's keys.
const Closed = TodoTarget + "closed"

// todoRow is a task's row: its link and its keys.
func todoRow(text string, t taskcli.Task, live func(string) bool) Row {
	r := Row{Text: text, Target: cmp.Or(TodoLink(t, live), NoLink), ID: TodoTarget + t.UUID}
	if t.UUID == "" {
		return r
	}
	op := func(o string) string { return TodoTarget + o + ":" + t.UUID }
	r.Keys = map[byte]string{'o': cmp.Or(todoPage(t), NoPage), 'a': op("spawn"), 'd': Closed, 's': Closed}
	if t.Status != "completed" {
		r.Keys['d'] = op("done")
		r.Keys['s'] = op("start")
		if t.Active() {
			r.Keys['s'] = op("stop")
		}
	}
	return r
}

// TodoAgent is the name the a key spawns a todo's agent under, so its row
// links to it while it runs.
func TodoAgent(uuid string) string { return "todo-" + uuid[:min(len(uuid), 8)] }

// TodoLink is where Enter on a todo goes (ADR-295), the first that applies:
// its agent while on the board (fleet_agent, a contributing session's agent,
// or the one its a key spawned); its session to resume (fleet_session, else
// the latest contributing session); its page or web link (todoPage); else
// its fleet_agent, so Enter says it is gone. "" when it has none. live says
// whether an agent is on the board.
func TodoLink(t taskcli.Task, live func(string) bool) string {
	sessions := todoSessions(t)
	agents := []string{t.Agent}
	for _, s := range slices.Backward(sessions) {
		agents = append(agents, s[0])
	}
	if t.UUID != "" {
		agents = append(agents, TodoAgent(t.UUID))
	}
	for _, a := range agents {
		if a != "" && live(a) {
			if tg := target(panels.TargetAgent, a); tg != "" {
				return tg
			}
		}
	}
	ids := []string{t.Session}
	for _, s := range slices.Backward(sessions) {
		ids = append(ids, s[1])
	}
	for _, id := range ids {
		if tg := target(panels.TargetSession, id); tg != "" {
			return tg
		}
	}
	return cmp.Or(todoPage(t), target(panels.TargetAgent, t.Agent))
}

// todoPage is a todo's page or web link: a "page:<name>" annotation (the
// latest), its source_url, else the first web link in an annotation.
func todoPage(t taskcli.Task) string {
	for _, a := range slices.Backward(t.Annotations) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(a.Description), "page:"); ok {
			if tg := target(panels.TargetPage, strings.TrimSpace(v)); tg != "" {
				return tg
			}
		}
	}
	if tg := target(panels.TargetURL, strings.TrimSpace(t.SourceURL)); tg != "" {
		return tg
	}
	for _, a := range t.Annotations {
		for w := range strings.FieldsSeq(a.Description) {
			if strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") {
				if tg := target(panels.TargetURL, strings.TrimRight(w, ".,;)")); tg != "" {
					return tg
				}
			}
		}
	}
	return ""
}

// todoSessions are the task's contributing sessions, the "session: <name>
// <profile> <id>" annotations fleet threads write (ADR-184), as name and
// id, "-" read as none.
func todoSessions(t taskcli.Task) [][2]string {
	var out [][2]string
	for _, a := range t.Annotations {
		v, ok := strings.CutPrefix(a.Description, "session:")
		f := strings.Fields(v)
		if !ok || len(f) != 3 {
			continue
		}
		out = append(out, [2]string{strings.TrimPrefix(f[0], "-"), strings.TrimPrefix(f[2], "-")})
	}
	return out
}

// target is kind:v when it parses as a panel target, else "".
func target(kind, v string) string {
	if v == "" {
		return ""
	}
	tg := kind + ":" + v
	if _, err := panels.ParseTarget(tg); err != nil {
		return ""
	}
	return tg
}

// oneLine is s cleaned of escapes and control characters, on one line.
func oneLine(s string) string { return strings.Join(strings.Fields(panels.Clean(s)), " ") }

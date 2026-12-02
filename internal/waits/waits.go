// Package waits is the "waits on you" list (ADR-167): everything fleet knows
// is waiting on the user, oldest first, one line each. It is pure data built
// from the board, the todo store (ADR-164), the admirals' unread reports and
// what extensions add (threads), so the overview's w view and the web
// mirror's /api/waits draw the same list. Each item also carries its
// section, context and parent, so the w view's tree (ADR-168) can group the
// list together with the work that does not wait on the user: running, open
// and quiet agents and threads.
package waits

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/todo"
)

// Kinds of item that come from an agent's state or mail. Todo items keep
// their todo kind (ask, promise, request, followup); a queue item is Queue.
const (
	Prompt   = "prompt"    // a prompt or picker is on the agent's screen
	Question = "question"  // its newest report is an unanswered question
	Blocked  = "blocked"   // its newest report is an unanswered blocked
	NoReport = "no report" // idle after a turn and never reported
	Report   = "report"    // an unread report in an admiral's box
	Queue    = "queue"     // a pending item in an agent's queue
	Thread   = "thread"    // an open thread with a next step (extensions)
	Working  = "working"   // an agent at work (section Running)
	Idle     = "idle"      // an agent idle with nothing asked (Open or Quiet)
)

// Sections of the tree, in the order of the user's attention
// (docs/design/thread-board.md). Paused threads come from extensions only.
const (
	Waiting = "waiting"
	Running = "running"
	Open    = "open"
	Quiet   = "quiet"
	Paused  = "paused"
	Stale   = "stale" // aged followups and next: lines, one key clears them (ADR-177)
)

// Sections is every section in rank order.
var Sections = []string{Waiting, Running, Open, Quiet, Paused, Stale}

// QuietAfter is how long an idle agent sits before it counts as Quiet.
const QuietAfter = 48 * time.Hour

// StaleAfter is how long a followup or a next: line waits before it moves
// to Stale (ADR-177): one nobody acted on in a working day is a record, not
// a wait.
const StaleAfter = 6 * time.Hour

// LiveFor is how long an admiral's ask stays in Waiting before it moves to
// Stale, which starts folded (ADR-266): the user acts on what is live today,
// and the sweep archives it after todo.MaxAge.
const LiveFor = 24 * time.Hour

// Item is one thing waiting on the user.
type Item struct {
	Kind   string    `json:"kind"`
	Source string    `json:"source"`          // the agent it comes from or names, else a topic, context or "admiral"
	Agent  string    `json:"agent,omitempty"` // the agent to show or answer; "" for an admiral item that names none
	Ask    string    `json:"ask"`             // one line
	Since  time.Time `json:"since"`
	Ref    string    `json:"ref,omitempty"` // todo or thread id
	// Section is one of Sections; Build sets Waiting where it is empty.
	Section string `json:"section,omitempty"`
	Ctx     string `json:"ctx,omitempty"`     // the user's context (ADR-164)
	Parent  string `json:"parent,omitempty"`  // the agent, thread or topic it belongs to
	Admiral string `json:"admiral,omitempty"` // the admiral that owns an admiral todo item
}

// Todo reports whether d (mark done) applies: an item of the todo store.
func (i Item) Todo() bool { return i.Ref != "" && i.Kind != Thread }

// Only is the items of one section; Only(items, Waiting) is the flat
// "waits on you" list.
func Only(items []Item, section string) []Item {
	var out []Item
	for _, it := range items {
		if it.Section == section {
			out = append(out, it)
		}
	}
	return out
}

// Answerable reports whether the overview's answer key applies to it: an
// agent on a prompt or an open question.
func (i Item) Answerable() bool {
	return i.Agent != "" && (i.Kind == Prompt || i.Kind == Question || i.Kind == Blocked)
}

// Input is what Build reads. Todos holds both admiral items and queue
// items; Reports holds the unread reports of every admiral box; Ctx is each
// agent's context, by name.
type Input struct {
	Agents  []*board.Agent
	Todos   []todo.Item
	Reports []mail.Msg
	Extra   []Item
	Ctx     map[string]string
}

// Build is the list, oldest first. A todo filed twice with the same text for
// the same owner shows once (the older), and an unread report is left out
// when the agent's own open question or block already shows it. An agent
// that waits on nothing is a Running, Open or Quiet row.
func Build(in Input, now time.Time) []Item {
	var out []Item
	asking := map[string]bool{}
	for _, a := range in.Agents {
		it, ok := agentItem(a, now)
		if !ok {
			it = agentRow(a, now)
		}
		out = append(out, it)
		if it.Kind == Question || it.Kind == Blocked {
			asking[a.Name] = true
		}
	}
	for _, m := range in.Reports {
		if m.Kind != mail.KindReport || asking[m.From] {
			continue
		}
		out = append(out, Item{Kind: Report, Source: m.From, Agent: m.From, Ask: todo.OneLine(m.Text), Since: m.T})
	}
	names := map[string]bool{}
	for _, a := range in.Agents {
		names[a.Name] = true
	}
	for _, t := range in.Todos {
		out = append(out, todoItem(t, names))
	}
	out = append(out, in.Extra...)
	for i := range out {
		fill(&out[i], in.Ctx, now)
	}
	out = dedupe(out)
	slices.SortStableFunc(out, func(a, b Item) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Ask, b.Ask))
	})
	return out
}

// agentItem is what the agent waits on the user for, if anything.
func agentItem(a *board.Agent, now time.Time) (Item, bool) {
	it := Item{Source: a.Name, Agent: a.Name, Since: a.StatusSince}
	switch {
	case a.OpenAsk():
		it.Kind, it.Ask, it.Since = a.Report.State, todo.OneLine(a.Report.Summary), a.Report.At
	case a.Status == "waiting":
		it.Kind, it.Ask = Prompt, todo.OneLine(a.LastLine)
		if it.Ask == "" {
			it.Ask = "prompt on screen"
		}
	case a.NoReport(now) || (!a.Interactive && a.UserNoReport(now)):
		it.Kind, it.Ask = NoReport, "idle, no report"
		if g := todo.OneLine(a.Goal); g != "" {
			it.Ask += ": " + g
		}
	default:
		return Item{}, false
	}
	return it, true
}

// agentRow is an agent that waits on nothing: at work, else Open (idle, or
// in error with its status as the kind) until it has been still so long it
// has gone quiet.
func agentRow(a *board.Agent, now time.Time) Item {
	it := Item{Kind: cmp.Or(a.Status, Idle), Section: Open, Source: a.Name, Agent: a.Name, Ask: todo.OneLine(a.Goal), Since: a.StatusSince}
	switch {
	case a.Status == Working:
		it.Section = Running
	case !a.StatusSince.IsZero() && now.Sub(a.StatusSince) >= QuietAfter:
		it.Section = Quiet
	}
	if it.Ask == "" {
		it.Ask = a.Status
	}
	return it
}

// todoItem is one todo as a row. A tweak on an agent's queue (queued,
// steer, prompt) waits on the agent, not the user: it is that agent's
// Running work until its done report closes it (ADR-177). An admiral's
// promise or request is fleet's work for the user, not the user's: it is
// Running too (ADR-266).
func todoItem(t todo.Item, agents map[string]bool) Item {
	if t.Queue != "" {
		it := Item{Kind: Queue, Source: t.Queue, Agent: t.Queue, Ask: t.Kind + ": " + todo.OneLine(t.Description), Since: t.Entry, Ref: t.ID(), Ctx: t.Ctx}
		if todo.Tweak(t.Kind) {
			it.Section = Running
		}
		return it
	}
	desc := todo.OneLine(t.Description)
	it := Item{Kind: t.Kind, Admiral: t.Admiral, Ask: desc, Since: t.Entry, Ref: t.ID(), Ctx: t.Ctx}
	if t.Kind == todo.Promise || t.Kind == todo.Request {
		it.Section = Running
	}
	it.Agent = mentioned(desc, agents, t.Admiral)
	it.Parent = cmp.Or(it.Agent, topic(desc), "admiral")
	it.Source = cmp.Or(it.Agent, topic(desc), t.Ctx, "admiral")
	return it
}

// mentioned is the first agent on the board that text names as a word,
// leaving out the admiral that filed it: the agent an admiral item is about.
func mentioned(text string, agents map[string]bool, admiral string) string {
	for _, w := range todo.Words(text) {
		if agents[w] && w != admiral {
			return w
		}
	}
	return ""
}

// topic is a short "topic: rest" prefix of text, up to three words and 24
// characters, else "".
func topic(text string) string {
	head, rest, ok := strings.Cut(text, ": ")
	head = strings.TrimSpace(head)
	if !ok || strings.TrimSpace(rest) == "" || head == "" || strings.Contains(head, "//") || len(head) > 24 || len(strings.Fields(head)) > 3 {
		return ""
	}
	return head
}

// fill gives an item its defaults: section Waiting (Stale when it has
// aged), the agent (else the source) as parent, and the agent's context.
func fill(it *Item, ctx map[string]string, now time.Time) {
	if it.Section == "" {
		it.Section = Waiting
		if stale(*it, now) {
			it.Section = Stale
		}
	}
	if it.Parent == "" {
		it.Parent = cmp.Or(it.Agent, it.Source)
	}
	if it.Ctx == "" {
		it.Ctx = ctx[it.Agent]
	}
}

// stale reports whether a waiting item has aged into Stale: an admiral's
// ask older than LiveFor (ADR-266), a followup or a next: line older than
// StaleAfter, or a followup that is a line the user typed into a closed
// agent's pane ("user: ..."), handed over with its queue: chat the user
// already saw, not a task (ADR-177).
func stale(it Item, now time.Time) bool {
	if it.Kind == todo.Ask {
		return now.Sub(it.Since) >= LiveFor
	}
	next := it.Kind == Queue && strings.HasPrefix(it.Ask, todo.Next+": ")
	if it.Kind != todo.Followup && !next {
		return false
	}
	return now.Sub(it.Since) >= StaleAfter || strings.HasPrefix(it.Ask, "user: ")
}

// dedupe keeps the oldest of items with the same owner and text (case and
// spacing ignored). Admiral todo items match whatever their kind and
// section: an ask and a promise that say the same thing are one wait
// (ADR-177, ADR-266). Other rows keep their kind and section in the key, so
// an agent's question never folds into a todo.
func dedupe(in []Item) []Item {
	best := map[string]int{}
	out := make([]Item, 0, len(in))
	for _, it := range in {
		kind := it.Kind + "\x00" + it.Section
		if it.Todo() && it.Kind != Queue {
			kind = "todo"
		}
		k := kind + "\x00" + it.Admiral + "\x00" + it.Source + "\x00" + strings.ToLower(strings.Join(strings.Fields(it.Ask), " "))
		if i, ok := best[k]; ok {
			if it.Since.Before(out[i].Since) {
				out[i] = it
			}
			continue
		}
		best[k] = len(out)
		out = append(out, it)
	}
	return out
}

// What Enter does with an item (ADR-177), from Action.
const (
	ActAnswer  = "answer"  // an agent on a prompt or an open ask: the answer input
	ActPeek    = "peek"    // an unread report: show the agent that sent it
	ActResume  = "resume"  // a thread: resume it
	ActAgent   = "agent"   // work for an agent: send it there, waking or resuming it
	ActAdmiral = "admiral" // the admiral's or the user's own item: prompt the admiral
	ActShow    = "show"    // a row that waits on nothing: put its agent in ▶
)

// Action is what Enter does with the item: it goes to its owner.
func (i Item) Action() string {
	switch {
	case i.Answerable():
		return ActAnswer
	case i.Kind == Report:
		return ActPeek
	case i.Kind == Thread:
		return ActResume
	case i.Section != Waiting && i.Section != Stale && (i.Kind == Queue || !i.Todo()):
		return ActShow
	case i.Agent != "":
		return ActAgent
	}
	return ActAdmiral
}

// Target is who Action sends the item to: the agent, else the admiral that
// owns it ("" when it is no send).
func (i Item) Target() string {
	switch i.Action() {
	case ActAgent:
		return i.Agent
	case ActAdmiral:
		return cmp.Or(i.Admiral, board.Main)
	}
	return ""
}

// Task is the text Enter sends to Target: one line, with the todo id the
// receiver closes it by.
func (i Item) Task() string {
	ref := ""
	if i.Todo() {
		ref = " [" + i.Ref + "]"
	}
	switch {
	case i.Kind == NoReport:
		return "The user asks from the overview: you are idle with no report. Report where you are with fleet_report (done, blocked, question or progress)."
	case i.Action() == ActAdmiral && ref != "":
		return "The user picked this waiting item from the overview, act on it now:" + ref + " " + i.Kind + ": " + i.Ask + " (close it with fleet_note done=" + i.Ref + " once handled)"
	}
	return "The user picked this waiting item from the overview, act on it now:" + ref + " " + i.Kind + ": " + i.Ask
}

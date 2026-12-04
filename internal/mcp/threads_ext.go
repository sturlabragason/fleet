package mcp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/threads"
)

// The threads admiral surface (docs/design/threads-peer-deliver.md "Threads"): one tool,
// fleet_thread, by action (ADR-126 §4.6); "where you left off" in the
// brief; an FYI line when an agent on a thread reports done. Fleet pauses,
// parks and resurfaces threads itself (ADR-272), so nothing here asks the
// user to.

var threadToolDefs = []tool{
	{"fleet_thread", "The user's open threads of work, derived from fleet's own records and sessions, by action. Fleet pauses a thread nobody is on after a day without activity, parks it after a week and resurfaces it on new activity by itself; show prints why ('auto: …'). list (default): open threads one line each (id, state, title, idle, next step) and ideas worth a look. show (thread): one thread's card, its context, pending tasks (linked admiral tasks and its agent's queue), how to resume and its evidence. pause (thread, text): pause the thread with its next step (park is accepted as the old name; a live agent on it is parked separately with fleet_park). letgo (thread, reason, decision): close it for good with the user's one-line reason; with pending tasks linked to it, it refuses until decision is done, delete or keep (ask the user which). link (name = task uuid, thread): tie an admiral task or queue item to the thread; unlink (name). reopen (thread): undo park or letgo. idea (text): capture an idea, no question to the user. start/stop (thread): mark the thread in focus. thread is an id or words from the title or branch.", obj(nil, map[string]any{
		"action":   map[string]any{"type": "string", "enum": []string{"list", "show", "pause", "park", "letgo", "reopen", "idea", "start", "stop", "link", "unlink"}},
		"name":     str("link, unlink: the task CLI task uuid"),
		"decision": str("letgo: what happens to its linked pending tasks: done, delete or keep"),
		"thread":   str("id or words of the thread (show, pause, letgo, reopen, start, stop)"),
		"text":     str("pause: the next step; idea: the idea in the user's words"),
		"reason":   str("letgo: one line why, from the user's words")})},
}

// Seams to the threads engine; tests replace them.
var (
	thrSnapshot = threads.Snapshot
	thrPark     = threads.Park
	thrRelease  = threads.ReleaseTasks
	thrLink     = threads.Link
	thrReopen   = threads.Reopen
	thrAddIdea  = threads.AddIdea
	thrStart    = threads.Start
	thrStop     = threads.Stop
	thrLoad     = threads.Load
	thrNow      = time.Now
)

// thrCache keeps a View for a few seconds so the brief and the after notes
// don't derive the threads on every tool call.
var thrCache struct {
	sync.Mutex
	home string
	at   time.Time
	v    threads.View
	ok   bool
}

const (
	thrCacheTTL  = 5 * time.Second
	thrQuickWait = 2 * time.Second
)

func thrConfig() threads.Config {
	c := thrLoad()
	if c.Cards <= 0 {
		c.Cards = 3
	}
	return c
}

// thrView is a fresh View when fresh, else the cached one when it is
// recent; quick ones wait at most thrQuickWait.
func (s *Server) thrView(fresh bool) (threads.View, bool) {
	now := thrNow()
	thrCache.Lock()
	if !fresh && thrCache.ok && thrCache.home == s.F.Home && now.Sub(thrCache.at) < thrCacheTTL {
		v := thrCache.v
		thrCache.Unlock()
		return v, true
	}
	thrCache.Unlock()
	wait := thrQuickWait
	if fresh {
		wait = 15 * time.Second
	}
	// Snapshot runs outside the lock so a slow one never holds up the
	// brief or an after note on another call.
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	v, err := thrSnapshot(ctx, s.F.Home, now)
	if err != nil {
		return threads.View{}, false
	}
	thrCache.Lock()
	thrCache.home, thrCache.at, thrCache.v, thrCache.ok = s.F.Home, now, v, true
	thrCache.Unlock()
	return v, true
}

func thrForget() {
	thrCache.Lock()
	thrCache.ok = false
	thrCache.Unlock()
}

// thrFind resolves q: an exact id first, then the engine's word match.
func thrFind(v threads.View, q string) (threads.Thread, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return threads.Thread{}, fmt.Errorf("fleet_thread: thread is required (an id or words of its title)")
	}
	for _, t := range v.Threads {
		if t.ID == q {
			return t, nil
		}
	}
	if t, ok := v.Find(q); ok {
		return t, nil
	}
	return threads.Thread{}, fmt.Errorf("fleet_thread: no thread matches %q; action=list shows them", q)
}

func thrIdle(t threads.Thread, now time.Time) string {
	if t.Touched.IsZero() {
		return ""
	}
	d := now.Sub(t.Touched)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// ThreadLine is one thread on one line: id, state, title, live agent, idle
// time and next step.
func ThreadLine(t threads.Thread, now time.Time) string {
	s := fmt.Sprintf("%s [%s] %s", t.ID, t.State, t.Title)
	if t.Live != "" {
		s += " · " + t.Live
		if t.Parked {
			s += " (parked)"
		}
	}
	if i := thrIdle(t, now); i != "" {
		s += " · " + i
	}
	if t.Next != "" {
		s += " · next: " + t.Next
	}
	return s
}

func renderThreadList(v threads.View) string {
	var b strings.Builder
	fmt.Fprintf(&b, "threads: %d active · %d quiet · %d paused · %d parked", v.Active, v.Quiet, v.Paused, v.Parked)
	if v.Focus != "" {
		b.WriteString(" · in focus: " + v.Focus)
	}
	b.WriteString("\n")
	n := 0
	for _, t := range v.Threads {
		if t.State.Open() && t.State != threads.Parked {
			b.WriteString(ThreadLine(t, v.Now) + "\n")
			n++
		}
	}
	if n == 0 {
		b.WriteString("no open threads\n")
	}
	if ideas := promotedIdeas(v, 5); len(ideas) > 0 {
		b.WriteString("Ideas worth a look:\n")
		for _, i := range ideas {
			fmt.Fprintf(&b, "- %s (seen %d×)\n", i.Text, i.Seen)
		}
	}
	for _, note := range v.Notes {
		b.WriteString("note: " + note + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func promotedIdeas(v threads.View, n int) []threads.Idea {
	var out []threads.Idea
	for _, i := range v.Ideas {
		if i.Promoted && !i.Archived && len(out) < n {
			out = append(out, i)
		}
	}
	return out
}

func renderThreadShow(t threads.Thread, now time.Time) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(threads.Card(t, now), "\n") + "\n")
	fmt.Fprintf(&b, "id %s · %s", t.ID, t.State)
	if t.Area != "" {
		b.WriteString(" · " + t.Area)
	}
	if t.Branch != "" {
		b.WriteString(" · " + t.Branch)
	}
	b.WriteString("\n")
	switch {
	case t.State == threads.LetGo && t.Reason != "":
		b.WriteString("let go: " + t.Reason + "\n")
	case t.Reason != "":
		b.WriteString(t.Reason + "\n")
	}
	if t.Ctx != "" {
		b.WriteString("ctx: " + t.Ctx + "\n")
	}
	for _, k := range t.Tasks {
		b.WriteString("task " + k.UUID + ": " + threads.TaskLine(k) + "\n")
	}
	ev := t.Evidence
	if len(ev) > 8 {
		ev = ev[len(ev)-8:]
	}
	for _, e := range ev {
		fmt.Fprintf(&b, "- %s %s %s", e.At.Format("2006-01-02 15:04"), e.Kind, e.Ref)
		if e.Text != "" {
			b.WriteString(": " + e.Text)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// thrOp is one fleet_thread action on a resolved thread.
type thrOp struct {
	ctx  context.Context
	home string
	a    args
	v    threads.View
	t    threads.Thread
}

// thrVerbs are the fleet_thread actions that take a thread; idea, link,
// unlink and list are handled before a thread is resolved.
var thrVerbs = map[string]func(thrOp) (string, error){
	"show":   func(op thrOp) (string, error) { return renderThreadShow(op.t, op.v.Now), nil },
	"pause":  thrPauseOp,
	"park":   thrPauseOp,
	"letgo":  thrLetGoOp,
	"reopen": thrSimpleOp(func(ctx context.Context, home, id string) error { return thrReopen(ctx, home, id) }, "reopened "),
	"start":  thrSimpleOp(func(ctx context.Context, home, id string) error { return thrStart(ctx, home, id) }, "in focus: "),
	"stop":   thrSimpleOp(func(ctx context.Context, home, id string) error { return thrStop(ctx, home, id) }, "stopped "),
}

func (s *Server) threadCall(_ string, a args) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := s.F.Home
	act := a.Action
	if act == "" {
		act = "list"
	}
	switch act {
	case "idea":
		return thrIdeaOp(ctx, home, a)
	case "link", "unlink":
		return thrLinkOp(ctx, home, act, a)
	}
	v, ok := s.thrView(true)
	if !ok {
		return "", fmt.Errorf("fleet_thread: the threads could not be read")
	}
	if act == "list" {
		return renderThreadList(v), nil
	}
	run, ok := thrVerbs[act]
	if !ok {
		return "", fmt.Errorf("fleet_thread: action must be list, show, pause, letgo, reopen, idea, start, stop, link or unlink")
	}
	t, err := thrFind(v, a.Thread)
	if err != nil {
		return "", err
	}
	defer thrForget()
	return run(thrOp{ctx: ctx, home: home, a: a, v: v, t: t})
}

func thrIdeaOp(ctx context.Context, home string, a args) (string, error) {
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "", fmt.Errorf("fleet_thread: idea needs text")
	}
	i, err := thrAddIdea(ctx, home, text, "admiral", "")
	if err != nil {
		return "", err
	}
	thrForget()
	if i.Seen > 1 {
		return fmt.Sprintf("idea noted again (seen %d×): %s", i.Seen, i.Text), nil
	}
	return "idea noted: " + text, nil
}

func thrLinkOp(ctx context.Context, home, act string, a args) (string, error) {
	id := ""
	if act == "link" {
		if id = strings.TrimSpace(a.Thread); id == "" {
			return "", fmt.Errorf("fleet_thread: link needs thread")
		}
	}
	if err := thrLink(ctx, home, strings.TrimSpace(a.Name), id); err != nil {
		return "", err
	}
	thrForget()
	return act + "ed " + a.Name, nil
}

func thrPauseOp(op thrOp) (string, error) {
	t := op.t
	next := strings.TrimSpace(op.a.Text)
	if next == "" {
		next = t.Next
	}
	if next == "" {
		return "", fmt.Errorf("fleet_thread: pause needs text, the next step to resume with")
	}
	if err := thrPark(op.ctx, op.home, t.ID, next); err != nil {
		return "", err
	}
	out := "paused " + t.ID + ": next: " + next
	if t.Live != "" && !t.Parked {
		out += "\n" + t.Live + " still runs on it; fleet_park it if the user wants it parked too"
	}
	return out, nil
}

func thrLetGoOp(op thrOp) (string, error) {
	id := op.t.ID
	reason := strings.TrimSpace(op.a.Reason)
	if reason == "" {
		reason = strings.TrimSpace(op.a.Text)
	}
	if reason == "" {
		return "", fmt.Errorf("fleet_thread: letgo needs reason, one line from the user's words")
	}
	if err := thrRelease(op.ctx, op.home, id, reason, strings.TrimSpace(op.a.Decision)); err != nil {
		if errors.Is(err, threads.ErrLinkedTasks) {
			return "", fmt.Errorf("fleet_thread: %s: %w; ask the user, then letgo again with decision", id, err)
		}
		return "", err
	}
	return "let go of " + id + ": " + reason, nil
}

// thrSimpleOp runs a state change that takes only the thread id. do wraps
// the thr* var so a test's override is seen at call time.
func thrSimpleOp(do func(ctx context.Context, home, id string) error, done string) func(thrOp) (string, error) {
	return func(op thrOp) (string, error) {
		if err := do(op.ctx, op.home, op.t.ID); err != nil {
			return "", err
		}
		return done + op.t.ID, nil
	}
}

// threadBrief is "Where you left off" (at most Cards cards), then quiet
// threads (at most 3) and ideas worth a look, as plain information; ""
// when there is nothing.
func (s *Server) threadBrief() string {
	if s.Agent != "" {
		return ""
	}
	v, ok := s.thrView(false)
	if !ok {
		return ""
	}
	return ThreadBrief(v, thrConfig().Cards)
}

// ThreadBrief renders the brief's threads sections from v.
func ThreadBrief(v threads.View, cards int) string {
	var b strings.Builder
	left := v.LeftOff(cards)
	if len(left) > 0 {
		b.WriteString("## Where you left off\n")
		for _, t := range left {
			b.WriteString(strings.TrimRight(threads.Card(t, v.Now), "\n") + "\n")
			b.WriteString("(fleet_thread thread=" + t.ID + ")\n\n")
		}
	}
	shown := map[string]bool{}
	for _, t := range left {
		shown[t.ID] = true
	}
	var quiet []threads.Thread
	for _, t := range v.QuietOnes(3 + len(left)) {
		if !shown[t.ID] && len(quiet) < 3 {
			quiet = append(quiet, t)
		}
	}
	if len(quiet) > 0 {
		b.WriteString("## Quiet\n")
		for _, t := range quiet {
			b.WriteString("- " + ThreadLine(t, v.Now) + "\n")
		}
		b.WriteString("\n")
	}
	if ideas := promotedIdeas(v, 3); len(ideas) > 0 {
		b.WriteString("## Ideas worth a look\n")
		for _, i := range ideas {
			fmt.Fprintf(&b, "- %s (seen %d×)\n", i.Text, i.Seen)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// reportDone matches a done report line in fleet_reports: "<time> <agent>: done: ...".
var reportDone = regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d (\S+): done: `)

// threadAfter is one FYI line per thread whose agent reported done while
// the thread still has a next step. It never asks: fleet keeps the thread
// open with that step and pauses it itself once it goes quiet.
func (s *Server) threadAfter(name string, a args, out string) string {
	if s.Agent != "" || name != "fleet_reports" || a.All {
		return ""
	}
	ms := reportDone.FindAllStringSubmatch(out, -1)
	if len(ms) == 0 {
		return ""
	}
	v, ok := s.thrView(false)
	if !ok {
		return ""
	}
	var agents []string
	for _, m := range ms {
		agents = append(agents, m[1])
	}
	return DoneFollowUp(v, agents)
}

// DoneFollowUp is one FYI line per thread (at most 3) whose agent reported
// done while the thread still has a next step.
func DoneFollowUp(v threads.View, agents []string) string {
	var b strings.Builder
	seen := map[string]bool{}
	n := 0
	for _, ag := range agents {
		for _, t := range v.Threads {
			if !t.State.Open() || t.Next == "" || seen[t.ID] {
				continue
			}
			if t.Live != ag && (len(t.Agents) == 0 || t.Agents[0] != ag) {
				continue
			}
			seen[t.ID] = true
			if n < 3 {
				fmt.Fprintf(&b, "\n[fleet] thread %s: %s done; fleet keeps it open with next step %s and pauses it once it goes quiet.", t.ID, ag, t.Next)
			}
			n++
			break
		}
	}
	return b.String()
}

const threadRow = "| `fleet_thread` | The user's open threads of work, derived by fleet, by `action`: `list`, `show`, `pause` (with the next step; not `fleet_park`, which is for agents), `letgo` (with the user's one-line reason), `reopen`, `idea`, `start`/`stop`. \"Where was I?\", \"what's open?\", \"pause that\", \"drop X\". Fleet pauses, parks and resurfaces threads itself. |\n"

const threadRule = "- When the user says \"we should also…\", \"later\", \"remind me\" or similar, call `fleet_thread action=idea` with their words, without asking. Never ask the user to pause, park or resume a thread, or which one: fleet does that itself, and thread counts are plain information. A \"[fleet] thread X: … done\" note after a tool result is FYI: pass it on in one line at most.\n"

func init() {
	Register(Extension{
		Name:  "threads",
		Tools: threadToolDefs,
		Call:  (*Server).threadCall,
		// pause, letgo and idea write the user's threads.
		IdentityBound: []string{"fleet_thread"},
		Parity: map[string]string{
			"threads": "fleet_thread",
			"tree":    "fleet_thread",
			"idea":    "fleet_thread",
		},
		Instructions: func(text string) string { return addRow(text, "`fleet_recall`", threadRow, threadRule) },
		After:        (*Server).threadAfter,
		Brief:        (*Server).threadBrief,
	})
}

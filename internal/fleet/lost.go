package fleet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

// RebootResumeText is the prompt an automatically resumed agent that is not
// interactive gets once its session is back (ADR-297).
const RebootResumeText = "[fleet] The machine restarted and fleet resumed your session. " +
	"Continue your task where you left off; a step that was running when it stopped may need redoing, so check git status first."

// lostOnReboot reports whether a paneless agent ended with the machine: its
// pane was last seen alive under another boot (ADR-297). An agent already
// gone before the reboot stays gone; one never stamped (an older fleet, or
// a system without a boot id) is gone as before.
func lostOnReboot(a *board.Agent, boot string) bool {
	return boot != "" && a.Boot != "" && a.Boot != boot && a.Status != string(status.Gone)
}

// autoResume reports whether fleet wakes a lost agent by itself after the
// reboot (ADR-297): one the user talks to (interactive), or one that was
// mid-task when the machine stopped. An agent whose last report is a done
// it got no prompt after, an idle one, and one whose automatic wake was
// already tried stay lost until someone wakes them.
func autoResume(a *board.Agent) bool {
	if a.Status != string(status.Lost) || a.LostFrom == "" || !a.LostTold {
		return false
	}
	if r := a.Report; r != nil && r.State == "done" && !a.PromptAt.After(r.At) {
		return false
	}
	if a.Interactive {
		return true
	}
	switch status.Status(a.LostFrom) {
	case status.Working, status.Stuck, status.Starting, status.Unknown, status.Waiting, status.Limited, status.Offline:
		return true
	}
	return false
}

// resumeOrder is the lost agents fleet wakes by itself, first to wake
// first: interactive ones, then leaders, then the rest, by name.
func resumeOrder(as []*board.Agent) []*board.Agent {
	var q []*board.Agent
	for _, a := range as {
		if autoResume(a) {
			q = append(q, a)
		}
	}
	rank := func(a *board.Agent) int {
		switch {
		case a.Interactive:
			return 0
		case a.Leader:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(q, func(x, y *board.Agent) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(x.Name, y.Name))
	})
	return q
}

// resumeLost wakes the next lost agent in resumeOrder, one per poll and one
// at a time, while memory is above the guard's floor and its lane is under
// max_working; an agent whose account the capacity gate holds is skipped
// (ADR-297). Unlike a user's wake, an automatic one is never forced.
func (f *Fleet) resumeLost(as []*board.Agent, now time.Time) {
	q := resumeOrder(as)
	if len(q) == 0 || f.lostWaking.Load() {
		return
	}
	var next *board.Agent
	for _, a := range q {
		if _, held := f.AccountHeld(a.Profile); !held {
			next = a
			break
		}
	}
	if next == nil {
		return
	}
	if low, _, _ := f.LowMemory(); low {
		return
	}
	sl := f.slots()
	errand := sl.lane(next)
	if lim := sl.limit(errand); lim > 0 && countBusy(f.Store.Load(), now, sl, errand) >= lim {
		return
	}
	if !f.lostWaking.CompareAndSwap(false, true) {
		return
	}
	c := *next
	f.goOrRun(func() {
		defer f.lostWaking.Store(false)
		f.autoWake(&c)
	})
}

// autoWake wakes one lost agent and records it. It is tried once per loss:
// a failure leaves the agent lost and tells its owner.
func (f *Fleet) autoWake(a *board.Agent) {
	log := logx.For("fleet")
	if err := f.Store.Update(func(b *board.Board) error {
		if cur, ok := b.Agents[a.Name]; ok {
			cur.LostFrom = ""
		}
		return nil
	}); err != nil {
		log.Warn("auto resume: not claimed", "agent", a.Name, "err", err)
		return
	}
	prompt := RebootResumeText
	if a.Interactive {
		prompt = "" // the user's conversation: back on screen, nothing typed into it
	}
	w, err := f.wake(a.Name, false, prompt)
	detail := "ok"
	switch {
	case err == nil && w.Status == string(status.Queued):
		detail = "requeued"
		log.Info("lost agent with no session queued again from its goal", "agent", a.Name)
	case err != nil:
		detail = "failed"
		log.Warn("auto resume failed", "agent", a.Name, "err", err)
		f.alertAdmiralBox(f.lostBox(a), fmt.Sprintf("fleet could not resume %s after the restart (%v); it stays lost: fleet_park action=wake name=%s (fleet wake %s).", a.Name, err, a.Name, a.Name))
	default:
		log.Info("auto resumed after reboot", "agent", a.Name, "interactive", a.Interactive, "was", a.Status)
	}
	f.Store.AppendEvent(board.Intervention(time.Now(), a, board.KindAutoResume, detail))
}

// requeueLost queues a lost ACP agent that has no session id to resume, so
// it starts again from its goal and card (ADR-297 item 4, as revive does
// after an outage). Its unsent prompts are held, as at a wake.
func (f *Fleet) requeueLost(name string) (*board.Agent, error) {
	if pane := f.paneOf(name); pane != "" {
		return nil, fmt.Errorf("agent %q still has pane %s; it is not lost", name, pane)
	}
	if err := holdPrompts(ACPPromptPath(f.Home, name)); err != nil {
		return nil, err
	}
	var a *board.Agent
	if err := f.Store.Update(func(b *board.Board) error {
		cur, ok := b.Agents[name]
		if !ok || cur.Status != string(status.Lost) {
			return fmt.Errorf("agent %q is no longer lost", name)
		}
		f.requeueEntry(cur, "queued again from its goal: no session to resume after the restart")
		c := *cur
		a = &c
		return nil
	}); err != nil {
		return nil, err
	}
	logx.For("fleet").Info("lost agent requeued from its goal", "agent", name)
	return a, nil
}

// wakePromptFile prepares a woken ACP agent's prompt file: a lost agent's
// unsent prompts are appended to <file>.held, never replayed into the
// session (ADR-297), and prompt ("" = none) is what the new host sends.
func (f *Fleet) wakePromptFile(a *board.Agent, prompt string) error {
	pf := ACPPromptPath(f.Home, a.Name)
	if a.Status == string(status.Lost) {
		if err := holdPrompts(pf); err != nil {
			return err
		}
	}
	if prompt == "" {
		return nil
	}
	if err := os.WriteFile(pf, []byte(prompt), 0o600); err != nil {
		return fmt.Errorf("write wake prompt: %w", err)
	}
	return nil
}

// holdPrompts appends the prompt file pf to pf.held and removes it, so
// prompts held at an earlier loss are kept.
func holdPrompts(pf string) error {
	b, err := os.ReadFile(pf)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read unsent prompts: %w", err)
	}
	h, err := os.OpenFile(pf+".held", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("hold unsent prompts: %w", err)
	}
	if _, err := h.Write(append(b, '\n')); err != nil {
		h.Close()
		return fmt.Errorf("hold unsent prompts: %w", err)
	}
	if err := h.Close(); err != nil {
		return fmt.Errorf("hold unsent prompts: %w", err)
	}
	if err := os.Remove(pf); err != nil {
		return fmt.Errorf("hold unsent prompts: %w", err)
	}
	return nil
}

// AdmiralRunning reports whether admiral name has a live pane, or is an
// external one fleet cannot see.
func (f *Fleet) AdmiralRunning(name string) bool {
	if name == "" {
		name = board.Main
	}
	return supervisor.IsExternal(f.Home, name) || f.admiralView(name).Pane != ""
}

// MayWake is CheckScope for a wake: any admiral may also wake a lost agent
// whose owning admiral is not running, on the owner's behalf; the agent
// keeps its owner (ADR-297).
func (f *Fleet) MayWake(me, agent string) error {
	err := f.CheckScope(me, agent)
	if err == nil {
		return nil
	}
	a, ok := f.Store.Load().Agents[agent]
	if ok && a.Status == string(status.Lost) && !f.AdmiralRunning(f.liveOwner(a.Owner())) {
		return nil
	}
	return err
}

// lostBox is where news about a lost agent goes: its owner's box, or
// main's when that admiral is not running to read it.
func (f *Fleet) lostBox(a *board.Agent) string {
	o := f.liveOwner(a.Owner())
	if o != board.Main && !f.AdmiralRunning(o) {
		o = board.Main
	}
	return mail.BoxOf(o)
}

// lostNote is one owner's share of the lost report.
type lostNote struct {
	auto, stay, held []string
	dirty            map[string][]string // dir -> agents with uncommitted changes there
	dirs             []string
}

// tellLost tells each owner, once, which of its agents the reboot took
// (ADR-297): which fleet resumes by itself and which stay lost, the queued
// prompts it holds rather than replays, and the checkouts left with
// uncommitted changes. An agent whose owner is not running goes to main.
func (f *Fleet) tellLost(as []*board.Agent) {
	by := map[string]*lostNote{}
	var boxes []string
	for _, a := range as {
		box := f.lostBox(a)
		n := by[box]
		if n == nil {
			n = &lostNote{dirty: map[string][]string{}}
			by[box] = n
			boxes = append(boxes, box)
		}
		f.noteLost(n, a, box)
	}
	for _, box := range boxes {
		f.tellAdmiralBox(box, by[box].text())
	}
}

func (f *Fleet) noteLost(n *lostNote, a *board.Agent, box string) {
	name := a.Name
	if o := f.liveOwner(a.Owner()); mail.BoxOf(o) != box {
		name += " (owner " + o + ", not running)"
	}
	switch {
	case autoResume(a) && a.Interactive:
		n.auto = append(n.auto, name+" (interactive, no prompt)")
	case autoResume(a):
		n.auto = append(n.auto, name)
	default:
		why := a.LostFrom
		if r := a.Report; r != nil && r.State == "done" && !a.PromptAt.After(r.At) {
			why = "done"
		}
		if why == "" {
			why = "?"
		}
		n.stay = append(n.stay, name+" ("+why+")")
	}
	if h := f.heldPrompts(a); h != "" {
		n.held = append(n.held, a.Name+": "+h)
	}
	if a.Dir != "" && CloseBlocker(a.Dir, ownResult(a)...) == "uncommitted changes" {
		if _, ok := n.dirty[a.Dir]; !ok {
			n.dirs = append(n.dirs, a.Dir)
		}
		n.dirty[a.Dir] = append(n.dirty[a.Dir], a.Name)
	}
}

func (n *lostNote) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "the machine restarted; %d agent(s) lost their process.", len(n.auto)+len(n.stay))
	if len(n.auto) > 0 {
		b.WriteString(" fleet resumes these on their sessions by itself, one at a time as memory and max_working allow: " + strings.Join(n.auto, ", ") + ".")
	}
	if len(n.stay) > 0 {
		b.WriteString(" These stay lost until woken (fleet_park action=wake name=<agent>, fleet wake <agent>; card, team and owner kept): " + strings.Join(n.stay, ", ") + ".")
	}
	if len(n.held) > 0 {
		b.WriteString(" Queued prompts are held, not replayed; send again what still matters: " + strings.Join(n.held, "; ") + ".")
	}
	for _, d := range n.dirs {
		fmt.Fprintf(&b, " Uncommitted changes in %s (%s).", d, strings.Join(n.dirty[d], ", "))
	}
	return b.String()
}

// heldPrompts sums up what a lost agent had queued and not been given: its
// open queue items (ADR-164) and an ACP host's unsent prompt file. "" when
// there is nothing.
func (f *Fleet) heldPrompts(a *board.Agent) string {
	var parts []string
	var items []todo.Item
	if _, err := TodoDo(func(ctx context.Context, s todo.Store) error {
		var err error
		items, err = s.Queue(ctx, a.Name)
		return err
	}); err != nil {
		logx.For("fleet").Warn("lost: queue not read", "agent", a.Name, "err", err)
	}
	if len(items) > 0 {
		var p strings.Builder
		fmt.Fprintf(&p, "%d queue item(s)", len(items))
		for i, it := range items {
			if i == 3 {
				p.WriteString(" …")
				break
			}
			fmt.Fprintf(&p, " %q", status.Cut(todo.OneLine(it.Description), 60))
		}
		parts = append(parts, p.String())
	}
	if _, err := os.Stat(ACPPromptPath(f.Home, a.Name)); err == nil {
		parts = append(parts, "unsent prompts, added to "+ACPPromptPath(f.Home, a.Name)+".held at its wake")
	}
	return strings.Join(parts, ", ")
}

package fleet

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/status"
)

// StartTimeout is how long a claimed queued agent may go without a pane
// before it is marked error, and how long an "unknown" agent (just started,
// not classified yet) counts as busy.
var StartTimeout = 2 * time.Minute

// busy reports whether an agent counts against max_working at now. unknown
// counts only for StartTimeout, so agents whose screen never matches a
// pattern can't freeze the queue; stuck stays busy (real CPU or a hang).
func busy(a *board.Agent, now time.Time) bool {
	switch status.Status(a.Status) {
	case status.Working, status.Stuck, status.Starting:
		return true
	case status.Unknown:
		since := a.StatusSince
		if since.IsZero() {
			since = a.Created
		}
		return now.Sub(since) < StartTimeout
	}
	return false
}

// pending reports whether an agent is queued or being started (no pane yet).
func pending(st string) bool {
	return st == string(status.Queued) || st == string(status.Starting)
}

// isErrand reports whether an agent runs in the errand lane (ADR-263):
// spawned naming effort light with no worktree, not a leader, not
// interactive. Errands get their own max_errands slots, so a quick
// question never waits on long work. The effort must be named: a plain
// no-worktree spawn defaults to light and an adopted session has no
// effort, and either may be long work.
func isErrand(a *board.Agent) bool {
	return a.Errand && a.NoWorktree && !a.Leader && !a.Interactive
}

// slots are the two lanes' caps: max_working and max_errands. With no
// errand slots, errands share the work lane as before ADR-263.
type slots struct{ work, errands int }

func (f *Fleet) slots() slots {
	p := f.livePrefs()
	return slots{work: f.workCap(p), errands: p.MaxErrands()}
}

// lane is the lane an agent queues and counts in: true for the errand
// lane. With max_working off there is no cap to keep errands out of.
func (sl slots) lane(a *board.Agent) bool { return sl.errands > 0 && sl.work > 0 && isErrand(a) }

// limit is the cap of a lane; 0 = no cap.
func (sl slots) limit(errand bool) int {
	if errand {
		return sl.errands
	}
	return sl.work
}

// countBusy counts the busy agents of one lane.
func countBusy(b *board.Board, now time.Time, sl slots, errand bool) int {
	n := 0
	for _, a := range b.Agents {
		if busy(a, now) && sl.lane(a) == errand {
			n++
		}
	}
	return n
}

// hasPending reports whether any agent of the lane is queued or starting.
// A queued agent whose account is held (ADR-218) doesn't count: it waits
// for its account, not its turn, so other accounts keep their FIFO.
func hasPending(b *board.Board, g *capacity.Gate, sl slots, errand bool) bool {
	for _, a := range b.Agents {
		if !pending(a.Status) || sl.lane(a) != errand {
			continue
		}
		if _, held := g.Held(a.Profile); a.Status == string(status.Queued) && held {
			continue
		}
		return true
	}
	return false
}

// QueueOrder returns the queued agents in start order: by queueKey (a
// moved agent's QueueRank, else Created), then name. The drain starts [0];
// the TUI shows its index+1 as "#n".
func QueueOrder(as []*board.Agent) []*board.Agent {
	var q []*board.Agent
	for _, a := range as {
		if a.Status == string(status.Queued) {
			q = append(q, a)
		}
	}
	sort.SliceStable(q, func(i, j int) bool {
		if ki, kj := queueKey(q[i]), queueKey(q[j]); ki != kj {
			return ki < kj
		}
		return q[i].Name < q[j].Name
	})
	return q
}

// enqueue writes the agent as queued when max_working is reached, memory
// is low, or others are already waiting (FIFO: a new spawn never jumps the
// queue). It returns nil, nil when there is a free slot and the caller
// should launch. wantWT is kept on the entry so the drain makes the same
// worktree choice the spawn asked for, whatever config.toml says by then;
// card is kept for the same reason (ADR-43), and so is the effort level
// (ADR-57) and the model the spawn named (ADR-100).
func (f *Fleet) enqueue(name, profile, dir, prompt string, wantWT bool, card *board.Card, role Role, effort, driver, model, mode string) (*board.Agent, error) {
	return f.enqueueWith(profile, func(now time.Time, note string) *board.Agent {
		a := &board.Agent{Name: name, Profile: profile, Patterns: f.Profiles[profile].Patterns, Dir: dir, Goal: prompt,
			Status: string(status.Queued), Created: now, StatusSince: now, NoWorktree: !wantWT, LastLine: note, Card: card,
			Leader: role.Leader, LeadBy: role.LeadBy, Interactive: role.Interactive, Errand: role.Errand, Effort: effort, Driver: boardDriver(driver), Model: model, Mode: mode}
		a.SetOwner(role.Admiral)
		return a
	})
}

// enqueueWith is enqueue for the queued entry build makes, which runs on
// profile.
func (f *Fleet) enqueueWith(profile string, build func(now time.Time, note string) *board.Agent) (*board.Agent, error) {
	sl := f.slots()
	errand := sl.lane(build(time.Time{}, "")) // build only makes the entry, so a probe tells its lane
	limit := sl.limit(errand)
	low, free, mem := f.LowMemory()
	off, since := f.Offline()
	gate := f.capacityGate(time.Now())
	hold, note := low || off, ""
	switch {
	case off: // a start would fail on the network (ADR-110)
		note = "waiting for the network (offline since " + since.Format("15:04") + ")"
	case low:
		note = LowMemoryNote(free, mem)
	}
	if limit <= 0 && !hold && !gate.Active() {
		return nil, nil
	}
	var a *board.Agent
	n := 0
	err := f.Store.Update(func(b *board.Board) error {
		now := time.Now()
		gate.Count(b.Agents)
		why, held := gate.Held(profile)
		if held && note == "" {
			note = why
		}
		if n = countBusy(b, now, sl, errand); !hold && !held && (limit <= 0 || n < limit && !hasPending(b, gate, sl, errand)) {
			return nil
		}
		hold = hold || held
		a = build(now, note)
		if burn.IsBurnAgent(a.Name) {
			a = nil
			return errBurnNoQueue
		}
		if _, taken := b.Agents[a.Name]; taken {
			name := a.Name
			a = nil
			return fmt.Errorf("agent %q already exists", name)
		}
		b.Agents[a.Name] = a
		if a.SessionID == "" { // a queued resume keeps the record until it starts (ADR-95)
			b.DropClosed(a.Name)
		}
		f.Store.AppendEvent(board.Event{Time: now, Agent: a.Name, From: "", To: a.Status})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if a != nil {
		logx.For("fleet").Info("queued", "agent", a.Name, "profile", a.Profile, "dir", a.Dir, "busy", n, "limit", limit, "errand", errand, "low_memory", low, "offline", off, "account", note)
	}
	return a, nil
}

// claimQueued runs inside Refresh's board update: with a free slot it marks
// the next queued agent starting and returns a copy to launch. A low memory
// reading holds the queue where it is: starting another agent now is what
// the guard is there to prevent.
// sl is max_working and max_errands as Refresh read them, outside the
// board lock: a config read must not happen while every other process
// waits on it. Each lane starts its own FIFO head when it has a free slot
// (ADR-263).
// g is the account gate (ADR-218), also built outside the lock: the first
// queued agent whose account admits it starts, and each one held for its
// account shows why.
func (f *Fleet) claimQueued(b *board.Board, now time.Time, low bool, sl slots, g *capacity.Gate) *board.Agent {
	if low {
		return nil
	}
	full := map[bool]bool{}
	for _, e := range []bool{false, true} {
		lim := sl.limit(e)
		full[e] = lim > 0 && countBusy(b, now, sl, e) >= lim
	}
	if full[false] && full[true] {
		return nil
	}
	g.Count(b.Agents)
	var a *board.Agent
	for _, q := range QueueOrder(b.Sorted()) {
		if full[sl.lane(q)] {
			continue
		}
		if err := burnWindowRefusal(q.Name, q.Card, now); err != nil {
			continue // never started late; the watchdog closes it
		}
		if why, held := g.Held(q.Profile); held {
			q.LastLine = why
			continue
		}
		if strings.HasPrefix(q.LastLine, "account ") {
			q.LastLine = ""
		}
		a = q
		break
	}
	if a == nil {
		return nil
	}
	a.Status, a.StatusSince, a.QueueRank = string(status.Starting), now, 0
	f.Store.AppendEvent(board.Event{Time: now, Agent: a.Name, From: string(status.Queued), To: a.Status})
	logx.For("fleet").Info("queue start", "agent", a.Name, "profile", a.Profile)
	c := *a
	return &c
}

// startQueued launches a claimed agent; Refresh runs it in a goroutine so the
// poll never waits on tmux or the tool's ready check.
func (f *Fleet) startQueued(a *board.Agent) {
	start := func() error {
		_, err := f.launch(a.Name, a.Profile, a.Dir, a.Goal, true, !a.NoWorktree, a.Card, Role{Leader: a.Leader, LeadBy: a.LeadBy, Interactive: a.Interactive, Admiral: a.Admiral, Errand: a.Errand}, a.Effort, queuedDriver(a), a.Model, a.Mode)
		return err
	}
	if a.SessionID != "" { // a queued resume (ADR-95)
		start = func() error { return f.resumeQueued(a) }
	}
	if err := start(); err != nil {
		logx.For("fleet").Error("queue start failed", "agent", a.Name, "err", err)
		if err := f.Store.Update(func(b *board.Board) error {
			// Only our claim turns into an error; a closed or re-spawned
			// agent is left alone.
			if cur, ok := b.Agents[a.Name]; ok && cur.Status == string(status.Starting) {
				now := time.Now()
				f.Store.AppendEvent(board.Event{Time: now, Agent: a.Name, From: cur.Status, To: string(status.Error)})
				cur.Status, cur.StatusSince, cur.LastLine = string(status.Error), now, "queue start failed: "+err.Error()
			}
			return nil
		}); err != nil {
			logx.For("fleet").Warn("queue start failure not saved", "agent", a.Name, "err", err)
		}
	}
}

// keepPending is the status of a queued or starting agent that has no pane:
// unchanged, except a start that never got a pane turns into an error.
func keepPending(a *board.Agent, now time.Time) string {
	if a.Status == string(status.Starting) && now.Sub(a.StatusSince) > StartTimeout {
		a.LastLine = "queue start timed out"
		return string(status.Error)
	}
	return a.Status
}

// queuedDriver is the driver a queued entry was spawned with.
func queuedDriver(a *board.Agent) string {
	if a.ACP() {
		return prefs.DriverACP
	}
	return prefs.DriverTmux
}

package fleet

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// followEvery is how often the resident poll checks an admiral's session
// store for a /clear (ADR-101); a store glob is too dear for every tick.
const followEvery = 15 * time.Second

// exitToldOpt marks an admiral pane whose exit was reported; every respawn
// of the pane (setAdmiralPaneOptsOf, fleet up) clears it.
const exitToldOpt = "@fleet_exit_told"

type admiralWatch struct {
	mu       sync.Mutex
	followed map[string]time.Time
	// forced is the session each admiral was last force-reset from, so a
	// reset that did not happen is not retried every tick.
	forced map[string]string
	// jobs counts the exit reports and follows still running, so a caller
	// can wait for a whole report (mail and wake) rather than part of it.
	jobs sync.WaitGroup
}

// watchAdmirals runs in the resident poll: it reports an admiral pane that
// exited, once, and keeps each live admiral's session.json on the session
// its tool is writing now (ADR-101).
func (f *Fleet) watchAdmirals(panes []tmux.PaneInfo, now time.Time) {
	for _, p := range panes {
		if p.Role != "sup" || p.Session != Session {
			continue
		}
		name := p.Admiral
		if name == "" {
			name = supervisor.Main
		}
		if p.Dead {
			if f.T.PaneOption(p.ID, exitToldOpt) == "" {
				f.admWatch.jobs.Go(func() {
					f.admiralExited(name, p)
				})
			}
			continue
		}
		f.admiralNotices(name, p, now)
		if f.followDue(name, now) {
			f.admWatch.jobs.Go(func() {
				f.followAdmiral(name)
			})
		}
	}
}

func (f *Fleet) followDue(name string, now time.Time) bool {
	f.admWatch.mu.Lock()
	defer f.admWatch.mu.Unlock()
	if f.admWatch.followed == nil {
		f.admWatch.followed = map[string]time.Time{}
	}
	if now.Sub(f.admWatch.followed[name]) < followEvery {
		return false
	}
	f.admWatch.followed[name] = now
	return true
}

func (f *Fleet) followAdmiral(name string) {
	unlock, err := supervisor.TryLockOf(f.Home, name)
	if err != nil {
		return // a reset or restart is running; it reads the session itself
	}
	defer unlock()
	// An ACP admiral's host transcript names the session, not the tool's store.
	if !f.SyncACPAdmiralSession(name) {
		f.FollowAdmiralSession(name)
	}
	f.forceHandoff(name)
}

// forceHandoff resets admiral name with --handoff once its context reaches
// supervisor.ForcePct: the warning at the handoff threshold went unheeded,
// and past about 80% the tool compacts on its own and fleet loses the
// handoff. Each session is forced at most once. The caller holds the admiral
// lock; tmux runs the reset after it is released.
func (f *Fleet) forceHandoff(name string) {
	if supervisor.IsExternal(f.Home, name) {
		return
	}
	s, ok := supervisor.LoadOf(f.Home, name)
	if !ok || s.SessionID == "" {
		return
	}
	if _, at, ok := supervisor.ReadHandoffOf(f.Home, name); ok && !s.Started.IsZero() && at.After(s.Started) {
		return // it handed off already; its own reset is on the way
	}
	used, limit, ok := supervisor.Fill(supervisor.CopilotHome(), s.SessionID)
	if !ok || !supervisor.ForceDue(used, limit) || !f.markForced(name, s.SessionID) {
		return
	}
	pct := supervisor.Pct(used, limit)
	log := logx.For("admiral")
	log.Warn("forcing a handoff", "admiral", name, "session_id", s.SessionID, "pct", pct, "force_pct", supervisor.ForcePct())
	f.Intervene(mail.BoxOf(name), board.KindContextWarning, fmt.Sprintf("forced handoff at %d%%", pct))
	f.T.Run("display-message", "-d", "8000", "-l", fmt.Sprintf("fleet: admiral %s at %d%% context ignored the handoff warning; resetting it with a handoff", name, pct))
	if _, err := f.T.Run("run-shell", "-b", supervisor.ResetShell(tools.Quote(f.Exe), name, s.SessionID)); err != nil {
		log.Error("forced handoff failed", "admiral", name, "err", err)
	}
}

// markForced records that admiral name's session id is being force-reset;
// false when it already was.
func (f *Fleet) markForced(name, id string) bool {
	f.admWatch.mu.Lock()
	defer f.admWatch.mu.Unlock()
	if f.admWatch.forced == nil {
		f.admWatch.forced = map[string]string{}
	}
	if f.admWatch.forced[name] == id {
		return false
	}
	f.admWatch.forced[name] = id
	return true
}

// FollowAdmiralSession moves admiral name's session.json to the session its
// tool is writing now (ADR-101), never to a session of one of fleet's
// agents, and logs a move. The caller holds the admiral lock.
func (f *Fleet) FollowAdmiralSession(name string) {
	agents := map[string]bool{}
	for _, a := range f.Store.Load().Agents {
		if a.SessionID != "" {
			agents[a.SessionID] = true
		}
	}
	from, to, err := supervisor.FollowOf(f.Home, name, f.Profiles, agents)
	log := logx.For("admiral")
	if err != nil {
		log.Warn("follow session", "admiral", name, "err", err)
	} else if to != "" {
		log.Info("session moved", "admiral", name, "from", from, "to", to)
	}
}

// admiralExited reports a dead admiral pane once. A restart or swap holds
// the admiral lock while its new process may die and be restored, so a held
// lock skips this tick; the pane is checked again under the lock.
func (f *Fleet) admiralExited(name string, p tmux.PaneInfo) {
	unlock, err := supervisor.TryLockOf(f.Home, name)
	if err != nil {
		return
	}
	defer unlock()
	out, err := f.T.Run("display-message", "-p", "-t", p.ID, "#{pane_dead}")
	if err != nil || strings.TrimSpace(out) != "1" || f.T.PaneOption(p.ID, exitToldOpt) != "" {
		return
	}
	f.T.SetPaneOption(p.ID, exitToldOpt, "1")
	f.reportAdmiralExit(name, p)
}

// reportAdmiralExit tells the main admiral that admiral name's pane exited;
// main's own exit can only go to the log and the status line.
func (f *Fleet) reportAdmiralExit(name string, p tmux.PaneInfo) {
	how := exitHow(exitOf(p, time.Now()))
	text := "admiral " + name + "'s pane exited (" + how + ")"
	log := logx.For("admiral")
	log.Warn("admiral pane exited", "admiral", name, "pane", p.ID, "exit", how)
	if name == supervisor.Main {
		f.T.Run("display-message", "-d", "8000", "-l", "fleet: the admiral's pane exited ("+how+"); fleet admiral restart brings it back")
		return
	}
	text += "; fleet admiral restart --name " + name + " brings it back"
	if m, err := f.Mail().ReportTo(name, mail.Admiral, "blocked", text); err != nil {
		log.Error("admiral exit report failed", "admiral", name, "err", err)
	} else {
		f.wakeBox(mail.Admiral, m.ID, name, "blocked", "[fleet] "+text+".")
	}
}

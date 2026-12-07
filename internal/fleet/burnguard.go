package fleet

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/runs"
)

// Burn guards fleet keeps itself, apart from the burn planner (ADR-190), so
// that a planner bug or a stray trigger cannot spend the user's quota: a burn
// agent spawns only with a window end on its card that has not passed, never
// waits in the spawn queue, never starts from it after its window, and is
// closed once its window ends.

// errBurnNoQueue refuses a burn agent the spawn queue would hold: a burn
// that cannot start now must not start later, outside its window.
var errBurnNoQueue = errors.New("a burn agent never waits in the spawn queue")

// burnWindowRefusal is why burn agent name may not spawn or start at now,
// nil when it may (or name is not a burn agent).
func burnWindowRefusal(name string, card *board.Card, now time.Time) error {
	if !burn.IsBurnAgent(name) {
		return nil
	}
	if card == nil || card.BurnUntil.IsZero() {
		return fmt.Errorf("%s is a burn agent with no burn window end on its card", name)
	}
	if !now.Before(card.BurnUntil) {
		return fmt.Errorf("%s: its burn window ended %s", name, card.BurnUntil.Local().Format("Mon 15:04"))
	}
	return nil
}

// burnRefused records a refused burn spawn in the event log and as a
// "refused" run in the run ledger and tells the admiral in one line.
func (f *Fleet) burnRefused(name, profile string, err error) {
	logx.For("burn").Warn("burn spawn refused", "agent", name, "profile", profile, "err", err)
	now := time.Now()
	f.Store.AppendEvent(board.Event{Time: now, Agent: name, Profile: profile, Kind: board.KindBurnRefused, Detail: err.Error()})
	// A run record too: the planner never plans a burn task again once its
	// agent has a run in the ledger, so a refused burn is not retried.
	rec := runs.Record{Name: name, Profile: profile, Created: now, Closed: now, Exit: "refused",
		Interventions: map[string]int{board.KindBurnRefused: 1}}
	if aerr := runs.Append(f.Home, rec); aerr != nil {
		logx.For("burn").Warn("record burn refusal", "agent", name, "err", aerr)
	}
	f.TellAdmiral("fleet burn: refused " + name + ": " + err.Error())
}

// burnExpired lists the burn agents on b whose window has ended at now (or
// that carry none): the watchdog closes them. One that reported done spends
// nothing and keeps its branch for review.
func burnExpired(b *board.Board, now time.Time) map[string]string {
	out := map[string]string{}
	for name, a := range b.Agents {
		if a.Report != nil && a.Report.State == "done" {
			continue
		}
		if err := burnWindowRefusal(name, a.Card, now); err != nil {
			out[name] = err.Error()
		}
	}
	return out
}

// closeExpiredBurns is the watchdog: it closes each burn agent whose window
// ended, logs it as a burn_kill intervention and tells the admiral.
func (f *Fleet) closeExpiredBurns(expired map[string]string, agents []*board.Agent) {
	for _, a := range agents {
		why, ok := expired[a.Name]
		if !ok {
			continue
		}
		name := a.Name
		_, told := burnKillTold.LoadOrStore(name, true)
		if !told {
			// Logged before the close so the closed run's record counts it.
			f.Store.AppendEvent(board.Intervention(time.Now(), a, board.KindBurnKill, why))
		}
		err := f.Close(name)
		if told {
			continue // closing already, or a close that failed: one line per agent
		}
		logx.For("burn").Warn("burn watchdog closed agent", "agent", name, "why", why, "err", err)
		f.TellAdmiral("fleet burn: closed " + name + ": " + why)
	}
}

// burnKillTold keeps the watchdog to one event and one admiral line per
// agent in this process, however often Refresh finds it past its window.
var burnKillTold sync.Map

// cardArgs appends the card's launch args (fleet burn's maximum reasoning
// effort) to extra.
func cardArgs(card *board.Card, extra []string) []string {
	if card == nil || len(card.Args) == 0 {
		return extra
	}
	return append(slices.Clone(extra), card.Args...)
}

package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/spend"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/tools"
)

// The recycle hint (DESIGN §7b, ADR-71). An agent whose context has been
// compacted again and again re-reads a nearly full context on every turn,
// and that is where most credits go. Once it crosses [defaults]
// recycle_compactions or recycle_aic its owner is told, once per agent, to
// hand the work to a fresh agent. A compaction counts once the context has
// refilled to near the size that triggered it (ADR-284) and the window is at
// least RecycleContextPct full; a working agent is told at its next idle,
// and a resumed agent keeps its told mark (ADR-285). Fleet does nothing to
// the agent itself.

// RecycleEvery is how often the overview reads every agent's spend for the
// recycle check. The spend cache makes an unchanged session file one stat.
var RecycleEvery = 30 * time.Second

// RecycleContextPct is the context fill below which a compaction does not
// count (ADR-285): an agent re-reading under half its window gains little
// from a fresh agent that has to rebuild its context.
const RecycleContextPct = 50

// RecycleLine is the wake line and mail text for a recycle hint; handoff is
// the budgeted handoff file fleet wrote for the fresh agent ("" = none).
func RecycleLine(name string, sp spend.Spend, handoff string) string {
	what := "has "
	switch sp.Compactions {
	case 0:
	case 1:
		what += "compacted once / "
	default:
		what += fmt.Sprintf("compacted %d times / ", sp.Compactions)
	}
	sp.Compactions = 0 // already said, not again as ⟲N
	what += "spent " + sp.Short()
	if !sp.HasAIC && sp.CacheRead > 0 {
		what += " (" + spend.Tokens(sp.CacheRead) + " of it cache reads)"
	}
	line := "[fleet] " + name + " " + what + ": hand over to a fresh agent — have it write result.md, close it, respawn with result.md plus a brief."
	if handoff != "" {
		line += " Brief: " + handoff
	}
	return line
}

// Transcript is the session file or folder of session id, "" when not
// exactly one is found.
func (f *Fleet) Transcript(id string) string {
	if id == "" {
		return ""
	}
	if found := sessions.Lookup(f.Profiles, id, ""); len(found) == 1 {
		return found[0].Path
	}
	return ""
}

// recycleHandoff writes the budgeted handoff (ADR-256) for a fresh agent
// taking over from name to ~/.fleet/handoffs and returns its path, "" when
// name has no transcript to build it from.
func (f *Fleet) recycleHandoff(name string, now time.Time) string {
	a := f.Store.Load().Agents[name]
	if a == nil {
		return ""
	}
	path := f.Transcript(a.SessionID)
	if path == "" {
		return ""
	}
	steps := slices.DeleteFunc(sessions.Steps(path), func(s sessions.Step) bool { return strings.HasPrefix(s.User, "[fleet]") })
	text := sessions.Handoff{
		Request:     a.Goal,
		Instruction: "Carry on with this task where " + name + " left off. Read its result.md first.",
		Steps:       steps,
		Log:         path,
		Tiers:       prefs.LoadHandoffTiers(),
	}.Text(sessions.HandoffBudget())
	dir := filepath.Join(f.Home, "handoffs")
	file := filepath.Join(dir, name+"-"+now.Format("20060102T150405")+".md")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logx.For("fleet").Warn("recycle handoff", "agent", name, "err", err)
		return ""
	}
	if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
		logx.For("fleet").Warn("recycle handoff", "agent", name, "err", err)
		return ""
	}
	return file
}

// checkRecycle starts a recycle scan at most once per RecycleEvery. Called
// from Refresh by the resident overview only; the scan runs off the poll,
// since a first read of a long session file can take a while.
func (f *Fleet) checkRecycle(agents []*board.Agent, now time.Time) {
	if now.Sub(f.lastRecycle) < RecycleEvery {
		return
	}
	f.lastRecycle = now
	var cands []board.Agent
	for _, a := range agents {
		if recycleCandidate(a) {
			cands = append(cands, board.Agent{Name: a.Name, Profile: a.Profile, SessionID: a.SessionID})
		}
	}
	if len(cands) > 0 {
		go f.recycleScan(cands, now)
	}
}

// recycleCandidate reports whether a is checked this scan: not told yet,
// with a session, and not mid-turn. A hand-over in the middle of a turn,
// least of all one on a steer, cuts work short; the next idle is at most a
// turn away (ADR-285).
func recycleCandidate(a *board.Agent) bool {
	return a.RecycleTold.IsZero() && a.SessionID != "" && a.Status != string(status.Working)
}

// recycleScan wakes the owner of each agent that has newly crossed a
// recycle threshold.
func (f *Fleet) recycleScan(agents []board.Agent, now time.Time) {
	r := f.livePrefs().Recycle()
	if r.Off() {
		return
	}
	due := map[string]spend.Spend{}
	for _, a := range agents {
		sp, ok := f.SpendOf(&a)
		if ok && r.Due(recycleCompactions(sp, autocompactAt(f.Profiles[a.Profile])), sp.AIC) {
			due[a.Name] = sp
		}
	}
	if len(due) == 0 {
		return
	}
	// Claim on the board first, so two processes can't both tell.
	var tell []string
	if err := f.Store.Update(func(b *board.Board) error {
		for name := range due {
			if a, ok := b.Agents[name]; ok && a.RecycleTold.IsZero() {
				a.RecycleTold = now
				f.Store.AppendEvent(board.Intervention(now, a, board.KindRecycleWake, ""))
				tell = append(tell, name)
			}
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("recycle claim failed; telling at the next poll", "err", err)
		return
	}
	for _, name := range tell {
		f.reportRecycle(name, due[name])
	}
}

// recycleCompactions is the compaction count the recycle threshold sees: 0
// until the context has grown back near the size that made the tool compact
// (ADR-284), since a just-compacted agent is about as cheap as a fresh one;
// 0 while the window is under RecycleContextPct full; and 0 when the tool
// compacted at fleet's own --autocompact cap (cap > 0) rather than at a full
// window (ADR-285). Claude transcripts carry no window size, and fleet runs
// Claude at --autocompact 250000 (ADR-195), so on a 1M window its compaction
// is that cap at work and the agent never gets past a quarter of the window.
func recycleCompactions(sp spend.Spend, autocompact int64) int {
	switch {
	case !sp.Refilled(), sp.Context > 0 && sp.Context < RecycleContextPct:
		return 0
	case autocompact > 0 && sp.CompactedAt*100 >= autocompact*spend.RefillPct:
		return 0
	}
	return sp.Compactions
}

// autocompactAt is the largest --autocompact token cap in p's context
// args, 0 when it sets none.
func autocompactAt(p tools.Profile) int64 {
	var most int64
	for _, args := range p.ContextArgs {
		for i, a := range args {
			v, ok := strings.CutPrefix(a, "--autocompact=")
			if !ok && a == "--autocompact" && i+1 < len(args) {
				v, ok = args[i+1], true
			}
			if n, err := strconv.ParseInt(v, 10, 64); ok && err == nil {
				most = max(most, n)
			}
		}
	}
	return most
}

// reportRecycle files the hint in the owner's mailbox and wakes the owner
// through the same pending-wake path as a stuck or no-report note.
func (f *Fleet) reportRecycle(name string, sp spend.Spend) {
	log := logx.For("fleet")
	log.Info("recycle hint", "agent", name, "compactions", sp.Compactions, "aic", sp.AIC)
	line := RecycleLine(name, sp, f.recycleHandoff(name, time.Now()))
	up := f.ReportBox(name)
	m, err := f.Mail().ReportTo(name, up, "question", "recycle: "+line[len("[fleet] "):])
	if err != nil {
		log.Error("recycle hint failed", "agent", name, "err", err)
		return
	}
	f.wakeBox(up, m.ID, name, "question", line)
}

// Send-time advice (ADR-195): fleet_send to a full or long-idle agent says
// a fresh agent would be cheaper. The text is still delivered.
const (
	// SendFullPct is the context fill above which a send warns.
	SendFullPct = 60
	// SendColdAfter is the idle time after which the agent's prompt cache
	// has expired, so its next turn rewrites the whole context.
	SendColdAfter = time.Hour
	// sendColdPct is the fill above which a cold rewrite is worth naming.
	sendColdPct = 30
)

// SendAdvice is the note fleet_send adds for agent name, "" when none: its
// context is over SendFullPct, or it has idled past SendColdAfter with more
// than sendColdPct of its context in use.
func (f *Fleet) SendAdvice(name string, now time.Time) string {
	a := f.Store.Load().Agents[name]
	if a == nil || a.SessionID == "" && !a.ACP() {
		return ""
	}
	sp, ok := f.SpendOf(a)
	if !ok {
		return ""
	}
	return sendAdvice(name, sp.Context, a.Status == "idle" && now.Sub(a.StatusSince) >= SendColdAfter)
}

func sendAdvice(name string, pct int, cold bool) string {
	const recipe = " For new work, have it write result.md, close it, and spawn a fresh agent with result.md plus a brief."
	switch {
	case pct > SendFullPct:
		return fmt.Sprintf("[fleet] %s is at %d%% context: every turn re-reads it.", name, pct) + recipe
	case cold && pct > sendColdPct:
		return fmt.Sprintf("[fleet] %s idled over an hour at %d%% context: its prompt cache expired, so this turn rewrites it all.", name, pct) + recipe
	}
	return ""
}

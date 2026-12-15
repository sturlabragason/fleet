package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/layout"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/team"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/wall"
)

// Model is the overview state.
type Model struct {
	style     Style             // classic or ghost, live (ADR-342)
	plates    map[string]int    // agent -> its ghost id plate number, kept for its life (ADR-342)
	traces    map[string]*trace // agent -> output changes a minute, for the ghost sparkline
	ctxPct    map[string]int    // agent -> context fill %, polled only in ghost
	ghost     ghostState        // the ghost header and title cards (ghost_header.go)
	be        Backend
	watch     loopWatch            // notices a stalled event loop (stall.go)
	still     bool                 // the header logo holds still (ADR-173)
	tick      int                  // housekeeping ticks seen, the header logo's frame
	agents    []*board.Agent       // display order: by tier, stable within a tier (tiers.go)
	bars      map[string]board.Bar // this frame's progress bars, squads rolled up (ADR-237)
	tierOf    map[string]int       // agent -> tier at the last arrange
	touched   time.Time            // last key, mouse event, wheel or fold toggle; the order holds still for freezeFor
	rowOff    int                  // first row line shown in tier mode
	unfold    bool                 // idle agents shown instead of behind the fold chip
	queuePos  map[string]int       // queued agent -> 1-based start position
	ciWait    map[string]bool      // agents whose handed-off branch waits on CI (ADR-267)
	onWall    map[string]bool
	pinned    map[string]bool
	teams     map[string]team.Info
	sel       string
	w, h      int
	msg       string
	msgAt     time.Time    // when msg was set; it clears after msgTTL
	target    string       // agent in the ▶ target slot, "" if none (DESIGN.md §5e)
	help      *keys.Viewer // ? overlay with the keys replaces the tiles; nil = closed
	rightDown bool         // right button pressed, the menu opens on its release
	stateDir  string
	cfg       layout.Config
	now       func() time.Time
	supCtx    [2]string // last label/colour set on the admiral border
	ctxSet    bool
	reports   int               // unread admiral reports behind the header's ● badge (ADR-36)
	offline   time.Time         // network down since (ADR-110); zero = up
	threads   []fleet.ThreadRef // open threads for the radar (ADR-270)
	adms      []AdmiralInfo
	badgeBy   string
	wv        *waitsView  // w: the waits on you list replaces the tiles (ADR-167)
	waitsSort int         // the w view's sort (s), kept while the overview runs
	ans       *answerView // r: answering one agent's prompt, over everything else
	tp        *themePick  // T: the theme picker above the tiles (ADR-175)
	bg        backdrop    // the flowing mark behind the tiles (ADR-176)
	juice     juice       // landing flash and today's count (ADR-247, juice.go)
	radarOff  bool        // v: the workstream radar strip hidden (ADR-249, radar.go)
	quitAt    time.Time   // a first q or Ctrl-C asked for the second that quits (quit.go)
	boot      *bootRun    // the ghost jack-in boot while it plays (ghost_boot.go)
	dive      *diveRun    // a ghost dive or surface while it plays (ghost_dive.go)

	themes *theme.Reloader // live reload of the theme files (ADR-201)
}

type agentsMsg struct {
	agents  []*board.Agent
	onWall  map[string]bool
	pinned  map[string]bool
	teams   map[string]team.Info
	target  string
	supCtx  [2]string
	reports int
	offline time.Time
	threads []fleet.ThreadRef
	ciWait  map[string]bool
	ctxPct  map[string]int
	adms    []AdmiralInfo
	badgeBy string
	ext     []any // extPoll's result
	events  eventBatch
	gauges  *Gauges // the ghost header's gauges; nil = not read this poll
	err     error
}

// wallMsg is the outcome of a wall action: a message for the header and,
// on success, the agent now in the ▶ slot (also selected).
// wallMsg reports a wall change: the message, the agent now in ▶ and, when
// it differs from target, where the cursor goes.
type wallMsg struct{ info, target, sel string }

// msgTTL is how long a header message replaces the hint line.
const msgTTL = 5 * time.Second

type pollMsg struct{}
type animMsg struct{}
type infoMsg string

// New builds a model. stateDir holds ui.json (cursor survives restarts).
func New(be Backend, stateDir string) *Model {
	m := &Model{be: be, onWall: map[string]bool{}, stateDir: stateDir, cfg: layout.Default, now: time.Now}
	m.watch.origin = time.Now()
	if stateDir != "" {
		m.juice.tail = &eventTail{store: board.NewStore(stateDir)}
	}
	if b, err := os.ReadFile(filepath.Join(stateDir, "ui.json")); err == nil {
		var s struct {
			Selected string
			BgPaused bool
			RadarOff bool
		}
		if json.Unmarshal(b, &s) == nil {
			m.sel, m.bg.paused, m.radarOff = s.Selected, s.BgPaused, s.RadarOff
		}
	}
	return m
}

// SetStill holds the header glint and the backdrop still: [defaults]
// animation = false, NO_COLOR or FLEET_NO_ANIM (ADR-173, ADR-176). A still
// backdrop is drawn once and never ticks.
func (m *Model) SetStill(v bool) { m.still = v }

func (m *Model) saveCursor() {
	if m.stateDir == "" {
		return
	}
	b, _ := json.Marshal(struct {
		Selected string
		BgPaused bool `json:",omitempty"`
		RadarOff bool `json:",omitempty"`
	}{m.sel, m.bg.paused, m.radarOff})
	if err := os.WriteFile(filepath.Join(m.stateDir, "ui.json"), b, 0o644); err != nil {
		logx.For("ui").Warn("selection not saved", "err", err)
	}
}

func (m *Model) poll() tea.Cmd {
	be, tail, ghost, gauges := m.be, m.juice.tail, m.style.Ghost, m.gaugePoll()
	return func() tea.Msg {
		if pb, ok := be.(PollBackend); ok {
			be = pb.ForPoll()
		}
		as, err := be.Refresh()
		// Re-tile on every poll: nothing else notices a status flip, so this
		// is what makes emphasis move when a pane starts waiting (§5b.3).
		_ = be.ApplyWall()
		l, c := be.SupCtx()
		var adms []AdmiralInfo
		var by string
		if ab, ok := be.(AdmiralBackend); ok {
			adms, by = ab.Admirals(), ab.BadgeBy()
		}
		var off time.Time
		if ob, ok := be.(OfflineBackend); ok {
			off = ob.OfflineSince()
		}
		var ths []fleet.ThreadRef
		if tb, ok := be.(ThreadsBackend); ok {
			ths = tb.Threads()
		}
		var ci map[string]bool
		if cb, ok := be.(CIWaitBackend); ok {
			ci = cb.CIWait()
		}
		var ctx map[string]int
		if xb, ok := be.(ContextBackend); ok && ghost {
			ctx = xb.Context()
		}
		return agentsMsg{ctxPct: ctx, gauges: gauges(be), ciWait: ci, events: tail.next(), ext: extPoll(be), offline: off, threads: ths, adms: adms, badgeBy: by, agents: as, onWall: be.OnWall(), pinned: be.Pinned(), teams: be.Teams(), target: be.Target(), supCtx: [2]string{l, c}, reports: be.Reports(), err: err}
	}
}

// Init starts polling.
func (m *Model) Init() tea.Cmd { return tea.Batch(m.poll(), anim(), m.bgStart(), m.bootStart()) }

// animEvery is the housekeeping tick: it expires header messages and steps
// the header word's glint (ADR-173). A tick that changes nothing leaves the
// view identical and bubbletea writes nothing. The backdrop has its own
// tick, bgFPS, that stops while it is paused or still (ADR-176).
const animEvery = time.Second

func anim() tea.Cmd {
	return tea.Tick(animEvery, func(time.Time) tea.Msg { return animMsg{} })
}

func pollLater() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return pollMsg{} })
}

func (m *Model) key(k string) tea.Cmd {
	if m.bootSkip() {
		return nil
	}
	if m.dive != nil { // a key ends a running dive at its end state first
		done := m.diveDone()
		return tea.Batch(done, m.key(k))
	}
	armed := m.quitAt
	m.quitAt = time.Time{}
	if k == "ctrl+c" {
		return m.quit(armed)
	}
	i := m.index()
	n := len(m.agents)
	move := func(d int) {
		if n == 0 {
			return
		}
		j := i + d
		if j < 0 || j >= n {
			return
		}
		m.sel = m.agents[j].Name
		m.saveCursor()
	}
	if k == "shift+enter" && (m.ans != nil || m.tp != nil || m.wv != nil || extView(m) != nil) {
		k = "enter" // only the tiles give Shift+Enter its own meaning (add)
	}
	if m.ans != nil {
		return m.answerKey(k)
	}
	if m.tp != nil {
		return m.themeKey(k)
	}
	if m.wv != nil {
		return m.waitsKey(k)
	}
	if v := extView(m); v != nil {
		return v.Key(m, k)
	}
	if m.help != nil {
		if m.help.Key(k) {
			m.help = nil
		}
		return nil
	}
	if tv, ok := m.tiers(); ok {
		switch k {
		case "left", "h", "right", "l", "up", "k", "down", "j":
			m.tierMove(tv, k)
			return nil
		case "enter":
			if ri := m.cellOf(tv); m.sel == foldSel || (ri >= 0 && ri < len(tv.cells) && tv.cells[ri] == foldSel) {
				m.toggleFold()
				return nil
			}
		}
	}
	if h := extKeys[k]; h != nil {
		return h(m)
	}
	switch k {
	case "q":
		return m.quit(armed)
	case "?":
		m.help = &keys.Viewer{View: keys.View{Overview: true, Tmux: m.be.WallEnabled()}}
		// The backdrop goes off under the help, and a tick patch (bgpatch.go)
		// may hold cells Bubble Tea's buffer doesn't know: repaint them all.
		return tea.ClearScreen
	case "X":
		return m.toggleAll()
	case "w":
		return m.openWaits()
	case "T":
		return m.openThemes()
	case "z":
		return m.togglePause()
	case "v":
		m.radarOff = !m.radarOff
		m.saveCursor()
		m.reveal()
	case "r":
		return m.openAnswer(m.selName())
	case "left", "h":
		move(-1)
	case "right", "l":
		move(1)
	case "up", "k":
		move(-m.cols())
	case "down", "j":
		move(m.cols())
	case "tab", "shift+tab":
		dir := 1
		if k == "shift+tab" {
			dir = -1
		}
		if m.be.WallEnabled() {
			return m.next(dir)
		}
		// No wall: just move the cursor through the waiting tiles, which
		// sort first, longest wait first.
		var waiting []string
		for _, a := range m.agents {
			if a.Shown() == "waiting" {
				waiting = append(waiting, a.Name)
			}
		}
		if len(waiting) == 0 {
			m.msg = wall.NothingWaitingMsg
			return nil
		}
		j := 0
		for x, nm := range waiting {
			if nm == m.sel {
				j = ((x+dir)%len(waiting) + len(waiting)) % len(waiting)
			}
		}
		m.sel = waiting[j]
		m.saveCursor()
		m.reveal()
	case "enter":
		return m.enter()
	case "a", "+", "shift+enter":
		return m.add()
	case "space":
		return m.preview()
	case "u":
		return m.undo()
	case "p":
		return m.pin()
	case "esc":
		if m.target == "" {
			return nil
		}
		if m.style.Ghost {
			return m.diveStart(true, m.target, m.untarget)
		}
		return m.untarget()
	case "R":
		if !m.be.WallEnabled() {
			m.msg = "R needs fleet up"
			return nil
		}
		be := m.be
		return func() tea.Msg {
			if err := be.ResetSup(); err != nil {
				return infoMsg("reset: " + err.Error())
			}
			return nil
		}
	case "O":
		return m.pickOwner()
	case "P":
		if !m.be.WallEnabled() {
			m.msg = "P needs fleet up"
			return nil
		}
		be := m.be
		return func() tea.Msg {
			if err := be.PickProfile(); err != nil {
				logx.For("ui").Error("profile picker", "err", err)
				return infoMsg("profile: " + err.Error())
			}
			return nil
		}
	case "g":
		if !m.be.WallEnabled() {
			m.msg = "g needs fleet up"
			return nil
		}
		be := m.be
		return func() tea.Msg {
			if err := be.Changes(); err != nil {
				logx.For("ui").Error("changes popup", "err", err)
				return infoMsg("changes: " + err.Error())
			}
			return nil
		}
	case "x":
		name, be := m.selName(), m.be
		if name == "" || !m.onWall[name] {
			m.msg = "x: " + name + " is not on the wall"
			return nil
		}
		return func() tea.Msg {
			if err := be.Hide(name); err != nil {
				logx.For("ui").Error("hide failed", "agent", name, "err", err)
				return infoMsg("hide " + name + ": " + err.Error())
			}
			return infoMsg(name + " off wall")
		}
	case "<", ">":
		return m.queueMove(k)
	case "1", "2", "4", "6", "9", "m":
		be := m.be
		return func() tea.Msg {
			if err := be.Preset(k); err != nil {
				return infoMsg(err.Error())
			}
			return infoMsg("wall layout " + k)
		}
	}
	return nil
}

// untarget is Esc: clear the ▶ target.
func (m *Model) untarget() tea.Cmd {
	m.target, m.msg = "", "▶ cleared"
	be := m.be
	return func() tea.Msg {
		if err := be.Untarget(); err != nil {
			logx.For("ui").Error("untarget", "err", err)
			return infoMsg("clear ▶: " + err.Error())
		}
		return nil
	}
}

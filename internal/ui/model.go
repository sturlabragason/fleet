package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	tea "charm.land/bubbletea/v2"
	zone "github.com/lrstanley/bubblezone/v2"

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
	adms    []AdmiralInfo
	badgeBy string
	ext     []any // extPoll's result
	events  eventBatch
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
	be, tail := m.be, m.juice.tail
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
		return agentsMsg{ciWait: ci, events: tail.next(), ext: extPoll(be), offline: off, threads: ths, adms: adms, badgeBy: by, agents: as, onWall: be.OnWall(), pinned: be.Pinned(), teams: be.Teams(), target: be.Target(), supCtx: [2]string{l, c}, reports: be.Reports(), err: err}
	}
}

// Init starts polling.
func (m *Model) Init() tea.Cmd { return tea.Batch(m.poll(), anim(), m.bgStart()) }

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

// Update handles messages; panics are logged and swallowed.
func (m *Model) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	m.watch.beatNow()
	prevMsg := m.msg
	defer func() { // runs after the recover below, so it sees its message too
		if m.msg != prevMsg {
			m.msgAt = m.now()
		}
	}()
	defer func() {
		if r := recover(); r != nil {
			logx.For("ui").Error("panic in Update", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			m.msg = fmt.Sprintf("internal error: %v (logged)", r)
			cmd = nil
		}
	}()
	_, m.bg.tickOnly = msg.(bgMsg) // View redraws only the backdrop after a tick
	m.bg.patched = false
	if _, ok := msg.(tea.RawMsg); ok { // a backdrop patch on its way out: nothing else changed
		return m, m.bgLanded()
	}
	if c, ok := extUpdate(m, msg); ok {
		return m, c
	}
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.bg.profile = msg.Profile
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.bg.lastView, m.bg.stale = "", true // Bubble Tea repaints the screen
		m.bg.resized = m.bg.inflight         // a patch still on its way would land on the new frame
		m.reveal()
	case agentsMsg:
		if msg.err != nil {
			m.msg = msg.err.Error()
		}
		m.onWall = msg.onWall
		m.pinned = msg.pinned
		m.teams = msg.teams
		m.target = msg.target
		m.reports = msg.reports
		m.offline = msg.offline
		m.threads = msg.threads
		m.ciWait = msg.ciWait
		m.adms, m.badgeBy = msg.adms, msg.badgeBy
		extApply(m, msg.ext)
		m.setAgents(msg.agents) // tiers need the wall and teams
		var more tea.Cmd
		if m.wv != nil {
			more = m.loadWaits()
		}
		return m, tea.Batch(pollLater(), m.syncSupCtx(msg.supCtx), more, m.applyEvents(msg.events))
	case waitsMsg:
		if m.wv != nil {
			m.wv.set(msg)
		}
	case waitsActedMsg:
		m.waitsActed(msg)
	case pendingMsg:
		m.gotPending(msg)
	case replyMsg:
		return m, m.gotReply(msg)
	case pollMsg:
		m.reloadTheme()
		return m, m.poll()
	case bgMsg:
		return m, m.bgTick(msg)
	case animMsg:
		if !m.still {
			m.tick++
		}
		m.juiceTick()
		if m.msg != "" && m.now().Sub(m.msgAt) >= msgTTL {
			m.msg = ""
		}
		return m, anim()
	case infoMsg:
		m.msg, m.msgAt = string(msg), m.now()
	case themeSavedMsg:
		m.themeSaved(msg)
	case wallMsg:
		m.msg, m.msgAt = msg.info, m.now()
		if msg.target != "" {
			m.target, m.sel = msg.target, msg.target
			if msg.sel != "" {
				m.sel = msg.sel
			}
			m.saveCursor()
			m.reveal()
		}
	case tea.KeyPressMsg:
		m.touch()
		return m, m.key(msg.String())
	case tea.MouseMsg:
		m.touch() // the pointer is over the overview: hold the order still
		return m, m.mouse(msg)
	}
	return m, nil
}

// mouse handles a click, release or wheel over the overview.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.wv != nil && m.ans == nil {
		return m.waitsMouse(msg)
	}
	if extViewOpen(m) || m.wv != nil || m.ans != nil || m.tp != nil {
		return nil
	}
	ms := msg.Mouse()
	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		step := 0
		switch msg.Button {
		case tea.MouseWheelUp:
			step = -1
		case tea.MouseWheelDown:
			step = 1
		}
		if step == 0 {
			return nil
		}
		if m.help != nil {
			m.help.Scroll(step)
		} else if tv, ok := m.tiers(); ok && ms.Y-m.top() >= tv.g.Top { // over the row area (below the header and cards)
			m.scrollRows(tv, step)
		}
		return nil
	case tea.MouseClickMsg:
		// The menu opens on the right button's release: opened on the press,
		// the release that follows would land outside its items and close it.
		if m.help == nil && msg.Button == tea.MouseRight {
			m.rightDown = true
		}
		return nil
	case tea.MouseReleaseMsg:
		if m.help != nil {
			return nil
		}
		// SGR mouse reports the released button; X10 says none, so a release
		// right after a right press counts too.
		if msg.Button == tea.MouseRight || msg.Button == tea.MouseNone && m.rightDown {
			m.rightDown = false
			if a := m.tileAt(msg); a != "" {
				m.sel = a
				m.saveCursor()
				return m.menu(a, ms.X, ms.Y)
			}
			return nil
		}
		if msg.Button != tea.MouseLeft {
			return nil
		}
		if zone.Get("fold").InBounds(msg) {
			m.toggleFold()
			return nil
		}
		if a := m.tileAt(msg); a != "" {
			m.sel = a
			m.saveCursor()
			return m.show()
		}
	}
	return nil
}

// tileAt is the name of the agent whose tile is under the pointer, or "".
func (m *Model) tileAt(msg tea.MouseMsg) string {
	for _, a := range m.agents {
		if zone.Get("tile-" + a.Name).InBounds(msg) {
			return a.Name
		}
	}
	return ""
}

func (m *Model) setAgents(as []*board.Agent) {
	first := len(m.agents) == 0
	as = m.arrange(as)
	m.agents = as
	m.queuePos = map[string]int{}
	for i, a := range fleet.QueueOrder(as) {
		m.queuePos[a.Name] = i + 1
	}
	if m.index() < 0 && len(as) > 0 && (m.sel != foldSel || !m.hasFold()) {
		m.sel = as[0].Name
	}
	if first { // the cursor restored from ui.json starts in view
		m.reveal()
	}
}

func (m *Model) index() int {
	for i, a := range m.agents {
		if a.Name == m.sel {
			return i
		}
	}
	return -1
}

func (m *Model) cols() int {
	return m.grid().Cols
}

func (m *Model) key(k string) tea.Cmd {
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
		return m.show()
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
		m.target, m.msg = "", "▶ cleared"
		be := m.be
		return func() tea.Msg {
			if err := be.Untarget(); err != nil {
				logx.For("ui").Error("untarget", "err", err)
				return infoMsg("clear ▶: " + err.Error())
			}
			return nil
		}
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

// wallReady reports whether the live wall is there, else says so.
func (m *Model) wallReady() bool {
	if !m.be.WallEnabled() {
		m.msg = "live wall needs `fleet up` (TUI must run inside the fleet tmux server)"
		return false
	}
	return true
}

// show puts the selected agent into the ▶ slot, or onto the wall when there
// is no target (the wall decides, DESIGN.md §5e).
func (m *Model) show() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		before, wasOn := be.Target(), be.OnWall()[name]
		ok, err := be.Show(name)
		if err != nil {
			logx.For("ui").Error("show failed", "agent", name, "err", err)
			return infoMsg("show " + name + ": " + err.Error())
		}
		if !ok {
			return infoMsg(wall.FullMsg)
		}
		return shownMsg(be, name, before, wasOn)
	}
}

// shownMsg says what a Show or Next did, from the ▶ agent before it and
// whether the agent was already on the wall: it replaced the ▶ pane, was
// appended, or was already there. When the ▶ pane is pinned the wall places
// the agent by its old rules instead (DESIGN.md §5e) and the cursor stays on
// the pinned agent, so p there unpins it.
func shownMsg(be Backend, name, before string, wasOn bool) wallMsg {
	beforeOn := before != "" && be.OnWall()[before]
	msg := wallMsg{info: wall.ShownMsg(name, before, wasOn, beforeOn), target: name}
	if !wasOn && before != "" && before != name && beforeOn {
		msg.sel = before
	}
	return msg
}

// add puts the selected agent onto the wall as a new pane.
func (m *Model) add() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		wasOn := be.OnWall()[name]
		ok, err := be.Add(name)
		if err != nil {
			logx.For("ui").Error("add failed", "agent", name, "err", err)
			return infoMsg("add " + name + ": " + err.Error())
		}
		if !ok {
			return infoMsg(wall.AddFullMsg)
		}
		if wasOn {
			return wallMsg{info: name + " on wall", target: name}
		}
		return wallMsg{info: name + " added to wall", target: name}
	}
}

// next puts the next (dir=+1) or previous (-1) waiting agent into the ▶ slot
// and moves the cursor to it.
func (m *Model) next(dir int) tea.Cmd {
	be := m.be
	return func() tea.Msg {
		before, on := be.Target(), be.OnWall()
		name, ok, err := be.Next(dir)
		if err != nil {
			logx.For("ui").Error("next waiting failed", "dir", dir, "err", err)
			return infoMsg("next waiting: " + err.Error())
		}
		if name == "" {
			return infoMsg(wall.NothingWaitingMsg)
		}
		if !ok {
			return infoMsg(wall.FullMsg) // cursor and ▶ stay put
		}
		return shownMsg(be, name, before, on[name])
	}
}

// undo swaps the last replace back (u); pressed again it redoes.
func (m *Model) undo() tea.Cmd {
	if !m.wallReady() {
		return nil
	}
	be := m.be
	return func() tea.Msg {
		msg, target, err := be.Undo()
		if err != nil {
			logx.For("ui").Error("undo failed", "err", err)
			return infoMsg("undo: " + err.Error())
		}
		return wallMsg{info: msg, target: target}
	}
}

// pin toggles the pin on the selected agent's pane (p).
func (m *Model) pin() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		on, err := be.TogglePin(name)
		if err != nil {
			logx.For("ui").Error("pin failed", "agent", name, "err", err)
			return infoMsg("pin " + name + ": " + err.Error())
		}
		if on {
			return infoMsg(name + " pinned " + pinMark)
		}
		return infoMsg(name + " unpinned")
	}
}

// preview opens the live preview popup for the selected agent (Space).
func (m *Model) preview() tea.Cmd {
	name, be := m.selName(), m.be
	if name == "" || !m.wallReady() {
		return nil
	}
	return func() tea.Msg {
		if err := be.Preview(name); err != nil {
			logx.For("ui").Error("preview failed", "agent", name, "err", err)
			return infoMsg("preview " + name + ": " + err.Error())
		}
		return nil
	}
}

// menu opens the right-click menu for an agent at overview cell x,y.
func (m *Model) menu(name string, x, y int) tea.Cmd {
	if !m.wallReady() {
		return nil
	}
	be := m.be
	return func() tea.Msg {
		if err := be.Menu(name, x, y); err != nil {
			logx.For("ui").Error("menu failed", "agent", name, "err", err)
			return infoMsg("menu: " + err.Error())
		}
		return nil
	}
}

// syncSupCtx updates the admiral border meter only when it changed.
func (m *Model) syncSupCtx(v [2]string) tea.Cmd {
	if m.ctxSet && v == m.supCtx {
		return nil
	}
	m.supCtx, m.ctxSet = v, true
	be := m.be
	return func() tea.Msg {
		if err := be.SetSupCtx(v[0], v[1]); err != nil {
			logx.For("ui").Warn("set admiral ctx", "err", err)
		}
		return nil
	}
}

// pickOwner is O: hand the selected agent to another admiral. With one
// admiral there is nobody to hand to, which it says.
func (m *Model) pickOwner() tea.Cmd {
	ab, ok := m.be.(AdmiralBackend)
	if !ok || len(m.adms) < 2 {
		m.msg = "only one admiral · fleet admiral add <name>"
		return nil
	}
	if m.sel == "" {
		return nil
	}
	name := m.sel
	return func() tea.Msg {
		if err := ab.PickOwner(name); err != nil {
			logx.For("ui").Error("owner picker", "agent", name, "err", err)
			return infoMsg("hand over: " + err.Error())
		}
		return nil
	}
}

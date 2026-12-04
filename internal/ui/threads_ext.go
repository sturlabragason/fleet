package ui

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/netwatch"
	"github.com/sturlabragason/fleet/internal/threadpage"
	"github.com/sturlabragason/fleet/internal/threads"
)

// ThreadViewBackend is what a Backend adds for the threads surfaces on the
// overview (docs/design/threads-peer-deliver.md "Threads"): the threads View and the three
// actions a card offers. Optional: without it the extension stays silent.
type ThreadViewBackend interface {
	// ThreadsHome keys the poll cache: one View per fleet home.
	ThreadsHome() string
	ThreadsConfig() threads.Config
	ThreadsView(ctx context.Context) (threads.View, error)
	// ResumeThread wakes the parked agent, adopts the session or spawns in
	// the dir; info is the header message.
	ResumeThread(ctx context.Context, t threads.Thread) (info string, err error)
	ParkThread(ctx context.Context, t threads.Thread) error
	LetGoThread(ctx context.Context, t threads.Thread, reason string) error
}

const (
	threadsEvery   = 30 * time.Second       // at most one Snapshot this often
	threadsTimeout = 5 * time.Second        // a Snapshot's deadline
	threadsWait    = 300 * time.Millisecond // how long a poll waits for the first Snapshot
	threadsAction  = 30 * time.Second       // resume, pause or let go
	pageTimeout    = 3 * time.Minute        // a page Sync: a Send's changes and a publish
	letGoReason    = "let go from the overview"
)

// Seams for tests: the view's derivation is tm-engine's, not the overview's.
var (
	leftOff    = func(v threads.View, n int) []threads.Thread { return v.LeftOff(n) }
	threadCard = threads.Card
	threadsNow = time.Now
	pageSync   = threadpage.Sync
)

// threadsCache is one fleet home's last View. The Snapshot runs off the
// poll in its own goroutine, so a slow source never holds up the board.
type threadsCache struct {
	mu   sync.Mutex
	view threads.View
	cfg  threads.Config
	have bool
	at   time.Time
	busy chan struct{} // open while a Snapshot runs
}

var threadsCaches sync.Map // home -> *threadsCache

func cacheOf(home string) *threadsCache {
	v, _ := threadsCaches.LoadOrStore(home, &threadsCache{})
	return v.(*threadsCache)
}

// get starts a Snapshot when the last one is older than threadsEvery and
// returns what is cached; before the first result it waits threadsWait.
// page syncs the threads page with a fresh View.
func (c *threadsCache) get(tb ThreadViewBackend, page bool) (threads.View, threads.Config, bool) {
	c.mu.Lock()
	if c.busy == nil && (c.at.IsZero() || threadsNow().Sub(c.at) >= threadsEvery) {
		done := make(chan struct{})
		c.busy, c.at = done, threadsNow()
		go func() {
			defer close(done)
			ctx, cancel := context.WithTimeout(context.Background(), threadsTimeout)
			defer cancel()
			cfg := tb.ThreadsConfig()
			v, err := tb.ThreadsView(ctx)
			if err == nil && page && cfg.Page {
				go syncPage(tb, v)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			c.busy, c.cfg = nil, cfg
			if err == nil {
				c.view, c.have = v, true
			}
		}()
	}
	busy, have := c.busy, c.have
	c.mu.Unlock()
	if !have && busy != nil {
		select {
		case <-busy:
		case <-time.After(threadsWait):
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.view, c.cfg, c.have
}

// CachedView is the poll cache's View for callers off the overview (the
// radar's and the away recap's fleet.Extension.Threads, ADR-272); it never
// syncs the page.
func CachedView(tb ThreadViewBackend) (threads.View, bool) {
	v, _, have := cacheOf(tb.ThreadsHome()).get(tb, false)
	return v, have
}

// pageSyncing keeps one page Sync at a time; a poll that finds one
// running skips its turn. pageWarned, guarded by it, is when a failed
// Sync last logged a warning.
var (
	pageSyncing atomic.Bool
	pageWarned  time.Time
)

// pageWarnEvery is the least time between two warnings for a failing Sync;
// the failures between them log at debug.
const pageWarnEvery = 10 * time.Minute

// syncPage applies the threads page's Send and republishes it
// (threadpage.Sync); it runs off the poll and only logs. It is held while
// fleet finds the network down (ADR-110): the first poll after it is back
// publishes.
func syncPage(tb ThreadViewBackend, v threads.View) {
	if ob, ok := tb.(OfflineBackend); ok && !ob.OfflineSince().IsZero() {
		return
	}
	if !pageSyncing.CompareAndSwap(false, true) {
		return
	}
	defer pageSyncing.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), pageTimeout)
	defer cancel()
	home := tb.ThreadsHome()
	r, err := pageSync(ctx, home, v, false)
	if err != nil {
		logPageErr(err)
		return
	}
	if r.Applied > 0 {
		cacheOf(home).stale()
	}
}

// logPageErr logs a failed Sync to fleet.log: a network error (an outage
// the probe has not caught yet) at debug, anything else as a warning at
// most once per pageWarnEvery.
func logPageErr(err error) {
	log := logx.For("ui")
	now := threadsNow()
	if netwatch.NetError(err.Error()) || now.Sub(pageWarned) < pageWarnEvery {
		log.Debug("threads page sync", "err", err)
		return
	}
	pageWarned = now
	log.Warn("threads page sync", "err", err)
}

// stale makes the next poll take a fresh Snapshot (after an action).
func (c *threadsCache) stale() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

type threadsPoll struct {
	have bool
	view threads.View
	cfg  threads.Config
	tb   ThreadViewBackend
}

// threadsDone is a card action's outcome.
type threadsDone struct {
	info string
	err  error
}

// threadsExt is the threads state of one overview model.
type threadsExt struct {
	tb      ThreadViewBackend
	view    threads.View
	cfg     threads.Config
	have    bool
	started bool // the start card was considered

	open  bool
	title string
	items []threads.Thread
	heads []string // the t list: a section header before item i, or ""
	sel   int
	off   int // first item drawn

	lastInput  time.Time
	focus      string
	focusSince time.Time
	hyperDone  bool   // the hyperfocus note was shown this focus stretch
	note       string // the hyperfocus note while it is on the header
}

var threadsExts sync.Map // *Model -> *threadsExt

func (m *Model) tx() *threadsExt {
	v, _ := threadsExts.LoadOrStore(m, &threadsExt{})
	return v.(*threadsExt)
}

type threadsView struct{}

func (threadsView) Open(m *Model) bool             { return m.tx().open }
func (threadsView) Key(m *Model, k string) tea.Cmd { return m.threadsKey(k) }
func (threadsView) Lines(m *Model) []string        { return m.threadsLines() }

func init() {
	Register(Extension{
		Name:   "threads",
		Poll:   threadsPollOf,
		Apply:  threadsApply,
		Update: threadsUpdate,
		View:   threadsView{},
		Keys:   map[string]func(*Model) tea.Cmd{"t": func(m *Model) tea.Cmd { m.openAllThreads(); return nil }},
		Badge:  threadsBadge,
	})
}

func threadsPollOf(be Backend) any {
	tb, ok := be.(ThreadViewBackend)
	if !ok {
		return nil
	}
	v, cfg, have := cacheOf(tb.ThreadsHome()).get(tb, true)
	return threadsPoll{have: have, view: v, cfg: cfg, tb: tb}
}

func threadsApply(m *Model, v any) {
	p, ok := v.(threadsPoll)
	if !ok {
		return
	}
	x := m.tx()
	x.tb = p.tb
	if !p.have {
		return
	}
	x.view, x.cfg, x.have = p.view, p.cfg, true
	if x.lastInput.IsZero() {
		x.lastInput = m.now() // the idle clock starts with the overview
	}
	if !x.started {
		x.started = true
		// A re-exec onto a new binary (ADR-62) keeps the environment, so the
		// card shows once per pane, not after every install.
		if os.Getenv(startShownEnv) == "" {
			_ = os.Setenv(startShownEnv, "1")
			if ts := leftOff(x.view, cardsOf(x.cfg)); len(ts) > 0 {
				x.show("where you left off", ts)
			}
		}
	}
	m.hyperfocus()
}

// startShownEnv marks a process (and its re-execs) that showed the start card.
const startShownEnv = "FLEET_THREADS_START_SHOWN"

func cardsOf(c threads.Config) int {
	if c.Cards > 0 {
		return c.Cards
	}
	return 3
}

// threadsUpdate observes input (idle return, skipping the hyperfocus note)
// and keeps that note on the header until the next input. Only an idle
// return and an action's outcome are handled here.
func threadsUpdate(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	x := m.tx()
	switch msg := msg.(type) {
	case threadsDone:
		m.msg = msg.info
		if msg.err != nil {
			m.msg = msg.err.Error()
		}
		return nil, true
	case animMsg:
		if x.note != "" && m.msg == x.note {
			m.msgAt = m.now() // held until the next input
		}
	case tea.MouseMsg:
		// A click counts as input but never opens the card: the overview
		// gets few clicks, so nearly every one came after an idle gap. A
		// click on an open card or list closes it on the release; it replaces
		// the board, so the click goes no further (core drops it anyway).
		x.lastInput = m.now()
		if x.note != "" && m.msg == x.note {
			m.msg = ""
		}
		x.note = ""
		if x.open {
			if _, ok := msg.(tea.MouseReleaseMsg); ok {
				x.open = false
			}
			return nil, true
		}
		return nil, false
	case tea.KeyPressMsg:
		now := m.now()
		last := x.lastInput
		x.lastInput = now
		if x.note != "" {
			if m.msg == x.note {
				m.msg = ""
			}
			x.note = ""
		}
		if x.open || x.cfg.IdleReturn <= 0 || now.Sub(last) < x.cfg.IdleReturn {
			return nil, false
		}
		if t, ok := x.focusThread(); ok {
			x.show("where you left off", []threads.Thread{t})
			return nil, true // this input opened the card
		}
	}
	return nil, false
}

// focusThread is the thread in focus: View.Focus, else the most recently
// touched open one.
func (x *threadsExt) focusThread() (threads.Thread, bool) {
	var best threads.Thread
	found := false
	for _, t := range x.view.Threads {
		if x.view.Focus != "" && t.ID == x.view.Focus {
			return t, true
		}
		if t.State.Open() && (!found || t.Touched.After(best.Touched)) {
			best, found = t, true
		}
	}
	return best, found
}

func (x *threadsExt) show(title string, ts []threads.Thread) {
	x.open, x.title, x.items, x.heads, x.sel, x.off = true, title, ts, nil, 0, 0
}

// openAllThreads is the t list: the open threads in the threads page's
// sections (threads.Sections), each under its header.
func (m *Model) openAllThreads() {
	x := m.tx()
	ps := threads.Sections(x.view)
	if len(ps) == 0 {
		m.msg = "no open threads"
		return
	}
	n := map[threads.Section]int{}
	for _, p := range ps {
		n[p.Section]++
	}
	ts, heads := make([]threads.Thread, len(ps)), make([]string, len(ps))
	for i, p := range ps {
		ts[i] = p.Thread
		if i == 0 || ps[i-1].Section != p.Section {
			heads[i] = fmt.Sprintf("%s · %d", p.Section, n[p.Section])
		}
	}
	x.show("open threads", ts)
	x.heads = heads
}

// hyperfocus shows "90 min on X. Y and Z are waiting on you." once per
// focus stretch, when [ext.threads] hyperfocus is set (off by default).
func (m *Model) hyperfocus() {
	x := m.tx()
	now := m.now()
	var cur threads.Thread
	for _, t := range x.view.Threads {
		if x.view.Focus != "" && t.ID == x.view.Focus || x.view.Focus == "" && m.target != "" && t.Live == m.target {
			cur = t
			break
		}
	}
	if cur.ID != x.focus {
		x.focus, x.focusSince, x.hyperDone = cur.ID, now, false
	}
	d := x.cfg.Hyperfocus
	if d <= 0 || cur.ID == "" || x.hyperDone || now.Sub(x.focusSince) < d {
		return
	}
	var waiting []string
	for _, a := range m.agents {
		if a.Shown() == "waiting" && a.Name != cur.Live {
			waiting = append(waiting, a.Name)
		}
	}
	if len(waiting) == 0 {
		return
	}
	x.hyperDone = true
	x.note = fmt.Sprintf("%d min on %s. %s waiting on you.", int(now.Sub(x.focusSince).Minutes()), cur.Title, nameList(waiting))
	m.msg = x.note
}

func nameList(ns []string) string {
	switch len(ns) {
	case 1:
		return ns[0] + " is"
	case 2, 3:
		return strings.Join(ns[:len(ns)-1], ", ") + " and " + ns[len(ns)-1] + " are"
	}
	return strings.Join(ns[:3], ", ") + " and others are"
}

func threadsBadge(m *Model) string {
	x := m.tx()
	if !x.have || !x.cfg.Header {
		return ""
	}
	open := false
	for _, t := range x.view.Threads {
		open = open || t.State.Open()
	}
	if !open {
		return ""
	}
	return lipgloss.NewStyle().Foreground(colIdle).Render(fmt.Sprintf("  threads: %d active · %d quiet", x.view.Active, x.view.Quiet))
}

func (m *Model) threadsKey(k string) tea.Cmd {
	x := m.tx()
	switch k {
	case "up", "k":
		x.sel = max(x.sel-1, 0)
		return nil
	case "down", "j":
		x.sel = min(x.sel+1, len(x.items)-1)
		return nil
	case "ctrl+c":
		return tea.Quit
	}
	x.open = false
	if x.sel >= len(x.items) || x.tb == nil {
		return nil
	}
	t, tb := x.items[x.sel], x.tb
	var act func(ctx context.Context) (string, error)
	switch k {
	case "enter":
		act = func(ctx context.Context) (string, error) { return tb.ResumeThread(ctx, t) }
	case "p":
		act = func(ctx context.Context) (string, error) { return "paused " + t.Title, tb.ParkThread(ctx, t) }
	case "l":
		act = func(ctx context.Context) (string, error) {
			return "let go of " + t.Title, tb.LetGoThread(ctx, t, letGoReason)
		}
	default:
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), threadsAction)
		defer cancel()
		info, err := act(ctx)
		cacheOf(tb.ThreadsHome()).stale()
		return threadsDone{info: info, err: err}
	}
}

// threadsLines draws the cards: as many as fit, the chosen one marked.
func (m *Model) threadsLines() []string {
	x := m.tx()
	now := x.view.Now
	if now.IsZero() {
		now = m.now()
	}
	idle := lipgloss.NewStyle().Foreground(colIdle)
	head := []string{lipgloss.NewStyle().Bold(true).Render(" " + x.title), ""}
	foot := []string{"", idle.Render(" ↑↓ choose · ⏎ resume · p pause · l let go · Esc close")}
	blocks := make([][]string, len(x.items))
	for i, t := range x.items {
		mark := "  "
		if i == x.sel {
			mark = "› "
		}
		for j, l := range strings.Split(strings.TrimRight(threadCard(t, now), "\n"), "\n") {
			switch {
			case j == 0 && i == x.sel:
				l = lipgloss.NewStyle().Bold(true).Render(mark + l)
			case j == 0:
				l = mark + l
			default:
				l = idle.Render("    " + l)
			}
			blocks[i] = append(blocks[i], " "+l)
		}
		blocks[i] = append(blocks[i], "")
		if i < len(x.heads) && x.heads[i] != "" {
			blocks[i] = append([]string{lipgloss.NewStyle().Bold(true).Foreground(colIdle).Render(" " + x.heads[i])}, blocks[i]...)
		}
	}
	room := max(m.h-1-len(head)-len(foot)-1, 1)
	x.off = min(x.off, x.sel)
	for x.off < x.sel && rows(blocks[x.off:x.sel+1]) > room {
		x.off++
	}
	lines := head
	used := 0
	for i := x.off; i < len(blocks); i++ {
		if used > 0 && used+len(blocks[i]) > room {
			lines = append(lines, idle.Render("   more ↓"))
			break
		}
		lines = append(lines, blocks[i]...)
		used += len(blocks[i])
	}
	return append(lines, foot...)
}

func rows(bs [][]string) int {
	n := 0
	for _, b := range bs {
		n += len(b)
	}
	return n
}

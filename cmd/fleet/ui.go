package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/netwatch"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/team"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/ui"
	"github.com/sturlabragason/fleet/internal/waits"
	"github.com/sturlabragason/fleet/internal/wall"
	"github.com/sturlabragason/fleet/internal/watch"
)

// backend adapts fleet + wall to ui.Backend.
type backend struct {
	f        *fleet.Fleet
	w        *wall.Wall
	enabled  bool
	owners   map[string]string // pane -> owner chip last set on its border
	supProf  string            // last @fleet_admiral_profile set on the admiral border
	otherCtx map[string]string // other admirals' pane -> profile|ctx|color last set
	// lastAct is when this overview last changed the wall (unix ns). A
	// shared snapshot taken before it is stale for this process (ADR-98).
	lastAct atomic.Int64
	// supCtx is the admiral meter the last snapshot poll computed, and
	// supAt when; polls only touch them, one at a time.
	supCtx [2]string
	supAt  time.Time
	// themeSeq numbers theme previews; themeRan, under themeMu, is the
	// last one applied, so a slow earlier preview never wins (theme_pick.go).
	themeSeq atomic.Int64
	themeMu  sync.Mutex
	themeRan int64
}

// supCtxEvery is how often a snapshot poll recomputes the admiral meter.
const supCtxEvery = 5 * time.Second

// acted records a wall change made by this overview.
func (b *backend) acted() { b.lastAct.Store(time.Now().UnixNano()) }

// ForPoll returns the backend for one overview poll. While the watcher is
// live and its shared snapshot is newer than this overview's last wall
// change, every tmux read of the poll comes from that snapshot, and the
// admiral meter is recomputed at most every 5 s: the overview runs no tmux
// of its own once a second (ADR-98). Otherwise it is b, as before.
func (b *backend) ForPoll() ui.Backend {
	if !b.enabled {
		return b
	}
	now := time.Now()
	if !watch.Live(b.f.Home, now) {
		return b
	}
	s, ok := watch.ReadSnapshot(b.f.Home, time.Unix(0, b.lastAct.Load()), now)
	if !ok {
		return b
	}
	return &pollBackend{backend: b, w: b.w.WithSnapshot(s), snap: s}
}

// pollBackend is backend reading one shared tmux snapshot.
type pollBackend struct {
	*backend
	w    *wall.Wall
	snap *tmux.Snapshot
}

func (p *pollBackend) ApplyWall() error        { return p.w.ApplyCached() }
func (p *pollBackend) OnWall() map[string]bool { return p.w.OnWall() }
func (p *pollBackend) Pinned() map[string]bool { return p.w.Pinned() }
func (p *pollBackend) Target() string          { return p.w.TargetAgent() }

// Admirals lists main only: the live `-t fleet:` is the session's current
// window, which is main, and a snapshot does not record the current window.
func (p *pollBackend) Admirals() []ui.AdmiralInfo {
	return p.admirals(func() ([]tmux.PaneInfo, error) { return p.snap.PanesOf(mainTarget()), nil })
}
func (p *pollBackend) SupCtx() (string, string) {
	if now := time.Now(); p.supAt.IsZero() || now.Sub(p.supAt) >= supCtxEvery {
		p.supCtx[0], p.supCtx[1] = p.backend.SupCtx()
		p.supAt = now
	}
	return p.supCtx[0], p.supCtx[1]
}

// Refresh reads the board when the watcher is live, and captures the panes
// itself when it is not. One refresher at a time is what keeps the border
// titles, the board and these cards from disagreeing (ADR-49), and it halves
// the tmux calls while the overview is open. Admiral wakes and the
// status-line badge are the watcher's alone then (its housekeeping, ADR-51):
// two wakers reading the same box raced each other, and an overview on an
// older binary set the badge differently every poll so it blinked (ADR-75).
func (b *backend) Refresh() ([]*board.Agent, error) {
	if watch.Live(b.f.Home, time.Now()) {
		return b.f.Store.Load().Sorted(), nil
	}
	return b.f.Refresh()
}

// ApplyWall re-tiles after every refresh, so emphasis follows status changes
// and the dwell/hold clock actually ticks. It is the cached apply: an
// unchanged layout costs a handful of read-only tmux calls and never touches
// a pane. It is a no-op (and never logs) when the TUI is not running inside
// the fleet server.
func (b *backend) ApplyWall() error {
	if !b.enabled {
		return nil
	}
	return b.w.ApplyCached()
}
func (b *backend) WallEnabled() bool { return b.enabled }

// Reports is how many reports the admiral has not read: the header badge (ADR-36).
func (b *backend) Reports() int { return b.f.UnreadReports() }

// Waits, Pending and Reply are the overview's w and r views (ADR-167).
func (b *backend) Waits() []waits.Item                        { return b.f.Waits(time.Now()) }
func (b *backend) Pending(name string) (fleet.Pending, error) { return b.f.Pending(name) }
func (b *backend) Reply(name string, r fleet.Reply, expect string) (string, error) {
	return b.f.Reply(name, r, expect)
}

// DoneWait and ThreadAction are the w tree's actions (ADR-168).
func (b *backend) DoneWait(it waits.Item) (string, error) {
	t, err := b.f.DoneWait(it)
	return t.Line(), err
}
func (b *backend) ThreadAction(id, action, reason string) error {
	return b.f.ThreadAction(id, action, reason)
}

// Threads heat the radar's areas (ADR-270).
func (b *backend) Threads() []fleet.ThreadRef { return b.f.Threads() }

// ActWait is ⏎ in the w view: the row goes to its owner (ADR-177).
func (b *backend) ActWait(it waits.Item, to string) (string, error) { return b.f.ActWait(it, to) }

// CIWait is the agents with a pending CI handoff (ADR-267).
func (b *backend) CIWait() map[string]bool {
	hs := b.f.Store.Load().Handoffs
	out := make(map[string]bool, len(hs))
	for n := range hs {
		out[n] = true
	}
	return out
}

func (b *backend) OfflineSince() time.Time {
	if off, since := b.f.Offline(); off {
		return since
	}
	return time.Time{}
}
func (b *backend) OnWall() map[string]bool {
	if !b.enabled {
		return map[string]bool{}
	}
	return b.w.OnWall()
}
func (b *backend) Teams() map[string]team.Info { return b.f.Teams.ByAgent() }
func (b *backend) Show(name string) (bool, error) {
	defer b.acted()
	p, _, err := b.f.PaneOrWake(name)
	if err != nil {
		return false, err
	}
	return b.w.Show(p)
}
func (b *backend) Add(name string) (bool, error) {
	defer b.acted()
	p, _, err := b.f.PaneOrWake(name)
	if err != nil {
		return false, err
	}
	return b.w.Add(p)
}
func (b *backend) Next(dir int) (string, bool, error) {
	defer b.acted()
	if !b.enabled {
		return "", true, nil
	}
	return b.w.Next(dir)
}
func (b *backend) Target() string {
	if !b.enabled {
		return ""
	}
	return b.w.TargetAgent()
}
func (b *backend) Untarget() error {
	defer b.acted()
	if !b.enabled {
		return nil
	}
	return b.w.Untarget()
}
func (b *backend) Undo() (string, string, error) {
	defer b.acted()
	if !b.enabled {
		return wall.NothingToUndoMsg, "", nil
	}
	return b.w.Undo()
}
func (b *backend) TogglePin(name string) (bool, error) {
	defer b.acted()
	p, err := b.f.Pane(name)
	if err != nil {
		return false, err
	}
	return b.w.TogglePin(p)
}
func (b *backend) Pinned() map[string]bool {
	if !b.enabled {
		return map[string]bool{}
	}
	return b.w.Pinned()
}

// Preview opens the live preview popup (the overview's Space).
func (b *backend) Preview(name string) error {
	_, err := b.f.T.Run(previewPopupArgs(tools.Quote(b.f.Exe), name, b.w.TargetAgent() != "")...)
	return err
}

// Menu opens the right-click menu for name. x,y are overview cells; tmux
// wants client cells, so the overview pane's offset is added.
func (b *backend) Menu(name string, x, y int) error {
	pane := os.Getenv("TMUX_PANE")
	off, err := b.f.T.Run("display-message", "-p", "-t", pane, "#{pane_left} #{pane_top}")
	if err != nil {
		return err
	}
	var left, top int
	_, _ = fmt.Sscan(off, &left, &top) // a bad parse puts the menu at the client's corner
	target, pins := b.w.TargetAgent(), b.w.Pinned()
	st := menuState{multi: len(b.f.AdmiralNames()) > 1, onWall: b.w.OnWall()[name], hasTarget: target != "", pinned: pins[name], targetPinned: pins[target]}
	args := menuArgs(tools.Quote(b.f.Exe), name, x+left, y+top, st)
	_, err = b.f.T.Run(append(args[:1:1], append([]string{"-t", pane}, args[1:]...)...)...)
	return err
}
func (b *backend) Hide(name string) error {
	defer b.acted()
	p, err := b.f.Pane(name)
	if err != nil {
		return err
	}
	return b.w.Hide(p)
}
func (b *backend) ToggleAll() (string, error) {
	defer b.acted()
	return b.w.ToggleAll()
}

// QueueMove reorders the spawn queue (ADR-269).
func (b *backend) QueueMove(name, place string) error {
	_, err := b.f.QueueMove(name, place)
	return err
}
func (b *backend) Preset(p string) error {
	defer b.acted()
	if !b.enabled {
		return nil
	}
	return b.w.SetPreset(p)
}

func (b *backend) SupCtx() (string, string) {
	if !b.enabled {
		return "", ""
	}
	b.syncAdmiralProfile()
	b.syncOtherCtx()
	used, max, ok := supervisor.CurrentFill(b.f.Home, b.f.T, mainTarget())
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%d%%", supervisor.Pct(used, max)), supervisor.BandFill(used, max)
}

func (b *backend) SetSupCtx(label, color string) error {
	if !b.enabled {
		return nil
	}
	pane, err := supervisor.FindPane(b.f.T, mainTarget())
	if err != nil {
		return nil //nolint:nilerr // no admiral, nothing to colour
	}
	if label == "" {
		b.f.T.Run("set-option", "-p", "-u", "-t", pane, "@fleet_ctx")
		_, err = b.f.T.Run("set-option", "-p", "-u", "-t", pane, "@fleet_ctx_color")
		return err
	}
	b.f.T.SetPaneOption(pane, "@fleet_ctx_color", color)
	return b.f.T.SetPaneOption(pane, "@fleet_ctx", label)
}

func (b *backend) ResetSup() error { return cmdAdmiralAct(b.f, []string{"reset"}) }

// PickProfile opens the admiral profile picker popup (the overview's P).
func (b *backend) PickProfile() error { return cmdAdmiralAct(b.f, []string{"pick"}) }

// Admirals lists the admirals with their colours (the overview's owner chips).
func (b *backend) Admirals() []ui.AdmiralInfo {
	return b.admirals(func() ([]tmux.PaneInfo, error) { return b.f.T.ListPanes(fleet.Session + ":") })
}

// admirals is Admirals with the pane list read by panes.
func (b *backend) admirals(panes func() ([]tmux.PaneInfo, error)) []ui.AdmiralInfo {
	var out []ui.AdmiralInfo
	for _, n := range b.f.AdmiralNames() {
		prof := b.f.Prefs.AdmiralProfile()
		if a, ok := supervisor.Find(b.f.Home, n); ok && a.Profile != "" {
			prof = a.Profile
		} else if s, ok := supervisor.LoadOf(b.f.Home, n); ok && s.Profile != "" {
			prof = s.Profile
		}
		out = append(out, ui.AdmiralInfo{Name: n, Profile: prof, Color: theme.AdmiralColor(supervisor.Slot(b.f.Home, n))})
	}
	b.syncOwners(len(out) > 1, panes)
	return out
}

func (b *backend) BadgeBy() string { return b.f.BadgeBy() }

// PickOwner opens the hand-over menu for agent (the overview's O).
func (b *backend) PickOwner(agent string) error { return ownerMenu(b.f, agent) }

// syncOwners tags each agent pane with its owner's chip for the wall border
// while several admirals exist, and clears the tags when only one is left.
// Only changes reach tmux.
func (b *backend) syncOwners(multi bool, list func() ([]tmux.PaneInfo, error)) {
	if !b.enabled {
		return
	}
	panes, err := list()
	if err != nil {
		return
	}
	ag := b.f.Store.Load().Agents
	names := b.f.AdmiralNames()
	ini := ui.OwnerInitials(names)
	if b.owners == nil {
		b.owners = map[string]string{}
	}
	for _, p := range panes {
		if p.Agent == "" || p.Role == "sup" || p.Role == "ov" {
			continue
		}
		want := ""
		if a, ok := ag[p.Agent]; ok && multi {
			want = ini[a.Owner()] + "|" + theme.AdmiralColor(supervisor.Slot(b.f.Home, a.Owner()))
		}
		if b.owners[p.ID] == want {
			continue
		}
		b.owners[p.ID] = want
		if want == "" {
			b.f.T.UnsetPaneOption(p.ID, "@fleet_owner")
			b.f.T.UnsetPaneOption(p.ID, "@fleet_owner_color")
			continue
		}
		txt, col, _ := strings.Cut(want, "|")
		b.f.T.SetPaneOption(p.ID, "@fleet_owner", txt)
		b.f.T.SetPaneOption(p.ID, "@fleet_owner_color", col)
	}
}

// syncAdmiralProfile keeps the admiral border's profile in step with
// session.json; tmux is only touched when the profile changed.
func (b *backend) syncAdmiralProfile() {
	s, ok := supervisor.Load(b.f.Home)
	if !ok || s.Profile == "" || s.Profile == b.supProf {
		return
	}
	pane, err := supervisor.FindPane(b.f.T, mainTarget())
	if err != nil {
		return
	}
	if b.f.T.SetPaneOption(pane, "@fleet_admiral_profile", s.Profile) == nil {
		b.supProf = s.Profile
	}
}

// syncOtherCtx keeps the context meter and profile on every other admiral's
// border current; main's go through SupCtx and SetSupCtx.
func (b *backend) syncOtherCtx() {
	for _, a := range supervisor.Admirals(b.f.Home) {
		pane, err := supervisor.FindPaneOf(b.f.T, mainTarget(), a.Name)
		if err != nil {
			continue
		}
		var prof string
		if s, ok := supervisor.LoadOf(b.f.Home, a.Name); ok {
			prof = s.Profile
		}
		var ctx, color string
		if used, max, ok := supervisor.CurrentFillOf(b.f.Home, b.f.T, mainTarget(), a.Name); ok {
			ctx, color = fmt.Sprintf("%d%%", supervisor.Pct(used, max)), supervisor.BandFill(used, max)
		}
		want := prof + "|" + ctx + "|" + color
		if b.otherCtx[pane] == want {
			continue // like syncOwners: only changes reach tmux
		}
		if b.otherCtx == nil {
			b.otherCtx = map[string]string{}
		}
		b.otherCtx[pane] = want
		if prof != "" {
			b.f.T.SetPaneOption(pane, "@fleet_admiral_profile", prof)
		}
		if ctx == "" {
			b.f.T.UnsetPaneOption(pane, "@fleet_ctx")
			continue
		}
		b.f.T.SetPaneOption(pane, "@fleet_ctx_color", color)
		b.f.T.SetPaneOption(pane, "@fleet_ctx", ctx)
	}
}

// Changes opens the what's new popup (DESIGN.md §5d) on the fleet client (the overview's g).
func (b *backend) Changes() error {
	_, err := b.f.T.Run(changesPopupArgs(tools.Quote(b.f.Exe))...)
	return err
}

// insideFleet reports whether this process runs in a pane of the fleet server.
func insideFleet(f *fleet.Fleet) bool {
	tm := os.Getenv("TMUX")
	if tm == "" || os.Getenv("TMUX_PANE") == "" {
		return false
	}
	sock := strings.SplitN(tm, ",", 2)[0]
	return filepath.Base(sock) == fleet.Socket
}

func cmdUI(f *fleet.Fleet) error {
	zone.NewGlobal()
	// Off-wall panes are captured every 5 s instead of every poll (DESIGN §7a).
	f.OffWallEvery = 5 * time.Second
	// The overview TUI starts queued spawns, runs the memory guard and does
	// the once-a-poll housekeeping (§7, §7a).
	f.DrainQueue = true
	f.Housekeeping = true
	f.Tips = true
	if netwatch.Enabled() { // outages are held, then resumed (ADR-110)
		f.NetProbe = netwatch.Probe
	}
	// It also runs done-checks nobody else picked up, off the UI loop (ADR-43).
	f.Async()
	runExtOpen(f)
	w := wall.New(f.T, fleet.Session)
	w.KeepFocus = true // keys typed after a click/Enter/Tab/a must still reach the overview
	be := &backend{f: f, w: w, enabled: insideFleet(f)}
	logx.For("ui").Info("start", "wall", be.enabled)
	m := ui.New(be, f.Home)
	still := !f.Prefs.Animation() || logo.Still(os.Getenv)
	m.SetStill(still)
	m.SetThemeReloader(themeReloader())
	if !still {
		m.SetBackdropSeed(rand.Uint64() | 1)
		m.SetBackdropStart(12)
	}
	m.SetBackdrop(os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb") // ADR-176
	p := newProgram(m)
	// A rebuilt bin/fleet takes over this pane (ADR-62).
	re := newUIReexec(f.Exe, "", probeBinary, p.Quit)
	ctx, stop := context.WithCancel(context.Background())
	go re.run(ctx, watch.StopEvery)
	go m.WatchLoop(ctx, 2*time.Second)              // a frozen overview logs its stacks
	if file := f.Prefs.LandingSound(); file != "" { // ADR-247
		m.SetLandingSound(func() { ui.PlaySound(ctx, file) })
	}
	runExtUI(ctx, f)
	_, err := p.Run()
	stop()
	handOver := re.halt()
	if err != nil {
		logx.For("ui").Error("exit", "err", err)
		return err
	}
	if handOver {
		if err := re.exec(f.Exe); err != nil {
			logx.For("ui").Error("re-exec", "err", err)
			return fmt.Errorf("restart the overview on the rebuilt binary: %w (run fleet up)", err)
		}
	}
	return nil
}

// Package fleet implements the core operations behind the CLI and TUI:
// spawn, refresh (status), send, peek and kill. It is the only place that
// combines tmux, tools, status and board.
package fleet

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/proc"
	"github.com/sturlabragason/fleet/internal/selfexe"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/summary"
	"github.com/sturlabragason/fleet/internal/team"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// Socket is the dedicated tmux server for agents: "fleet", or a
// "fleet-*" name from $FLEET_SOCKET so a demo or second install runs on a
// server of its own (pair it with its own FLEET_HOME).
var Socket = socketName(os.Getenv("FLEET_SOCKET"))

func socketName(env string) string {
	if strings.HasPrefix(env, "fleet-") && !strings.ContainsAny(env, "/ \t") {
		return env
	}
	return "fleet"
}

const (
	// Session holds every agent window and the main window.
	Session = "fleet"
	// WindowPrefix names hidden per-agent windows.
	WindowPrefix = "ag-"
)

// Fleet bundles the dependencies.
type Fleet struct {
	T        *tmux.Client
	Store    *board.Store
	Home     string
	Exe      string
	Profiles map[string]tools.Profile
	Patterns status.Sets
	// Prefs are the local, uncommitted spawn preferences (ADR-13).
	Prefs *prefs.Prefs
	// Teams is teams.json in the same home (DESIGN.md §5c).
	Teams *team.Store
	// Paste types a mail nudge into a pane and presses Enter; nil = tmux
	// paste (tests replace it).
	Paste func(pane, text string) error
	// SupPane reads the admiral pane: idle or not and its input box; nil =
	// tmux and the admiral profile's patterns (tests replace it).
	SupPane func() AdmiralView
	// AdmiralPane is SupPane for an admiral other than main (§6.12).
	AdmiralPane func(name string) AdmiralView
	// TypeText pastes text into a pane without Enter and PressKeys sends tmux
	// key names; nil = tmux (tests replace them). Report wakes use them so
	// Enter is pressed only after the input box is checked (ADR-36).
	TypeText  func(pane, text string) error
	PressKeys func(pane string, keys ...string) error
	// CloseLater schedules closing an agent after its report returns; nil =
	// tmux run-shell (tests replace it).
	CloseLater func(name string) error
	// RunHandoff starts one CI poll of an agent's handoff (ADR-267); nil =
	// `fleet merge --handoff` through tmux run-shell (tests replace it).
	RunHandoff func(name string) error
	// Tell delivers fleet's own reply to an agent, such as a refused done
	// (ADR-160); nil = Queue (tests replace it).
	Tell func(name, text string) error
	// Clients lists the attached tmux clients (active pane, last key
	// press); nil = tmux list-clients (tests replace it, ADR-61).
	Clients func() []ClientSeen
	// Go runs a job off the caller's goroutine: the done-check after a done
	// report (ADR-43), which may take minutes. The MCP servers set it so the
	// agent's fleet_report returns at once; nil runs the job inline, which
	// is what the one-shot CLI (the process exits on return) and tests need.
	Go func(func())
	// OffWallEvery is how often Refresh captures an agent pane that is not
	// on the wall; 0 = every Refresh. The overview TUI sets it (DESIGN §7a).
	OffWallEvery time.Duration
	// ShareSnapshot, when set, makes Refresh read tmux with one snapshot
	// (every pane plus the window options the wall reads) instead of a plain
	// list-panes, and hands it over with this refresh's own pane tags
	// applied. The watcher sets it and writes the snapshot to a file the
	// overview reads instead of running tmux (ADR-98).
	ShareSnapshot func(*tmux.Snapshot)
	// DrainQueue lets Refresh start the oldest queued agent when a working
	// slot is free, and lets the memory guard park an idle agent when RAM
	// runs low (DESIGN §7, §7a). The overview TUI, the admiral's MCP
	// server and `fleet ls` set it; the board lock keeps two of them from
	// starting the same agent twice.
	DrainQueue bool
	// DrainSync launches a claimed queued agent in this goroutine instead
	// of a background one. One-shot commands (`fleet ls`) set it: their
	// process exits before a goroutine could finish the launch.
	DrainSync bool
	// Housekeeping runs the once-a-poll jobs that belong to a resident
	// fleet: admiral wakes, the done sweep and dead-pane reaping. The
	// watcher sets it (it is the resident poll, ADR-49); the overview TUI
	// sets it too and does the work itself only while no watcher is live.
	Housekeeping bool
	// retainedAt is the resident poll's last retention pass (retain.go).
	retainedAt time.Time
	// pagesAt and pagesBusy pace the decision-page answer check (pages.go).
	pagesAt   time.Time
	pagesBusy atomic.Bool
	// asksNext (unix nanos) and asksBusy pace the Ask box check (asks.go).
	asksNext atomic.Int64
	asksBusy atomic.Bool
	// Tips lets the resident poll move the tip rotation and set the status
	// line's tip (ADR-259). The watcher and the overview set it.
	Tips bool
	// tipsNext (unix nanos) paces the tip rotation (tips.go).
	tipsNext atomic.Int64
	// RotateEvents makes the retention pass rotate events.jsonl. Only the
	// watcher sets it, so one process owns the rename (ADR-154).
	RotateEvents bool
	// FreeMem reads free memory for the guard; nil = /proc/meminfo (tests
	// replace it).
	FreeMem func() (uint64, error)
	// NetProbe reports whether the network is up; the resident poll calls
	// it (ADR-110). nil switches outage handling off (tests, one-shots).
	NetProbe func() bool
	// NetSync runs the probe in the poll instead of the background (tests).
	NetSync bool
	net     netState
	// SummaryModel replaces the model behind PeekSummary; nil builds the
	// CLI backend from the [summary] section of config.toml. Tests set it.
	SummaryModel summary.Model
	// BuildGraph starts a background build of dir's code graph and says
	// whether it did (ADR-282); nil = never (tests). Open sets it.
	BuildGraph func(ctx context.Context, dir string) bool
	// LookCmd reports whether a profile's command can be run; nil = look
	// in ~/.local/bin, PATH and a login shell (tests replace it).
	LookCmd func(cmd string) error
	// ModelProbe asks a profile's tool, already set to its model, which
	// models it offers (ADR-112); nil starts its ACP server (tests set it).
	ModelProbe  func(profile string, p tools.Profile) (acp.Models, error)
	modelCache  modelCache
	summarizer  *summary.Summarizer
	summaryMu   sync.Mutex
	wakeMu      sync.Mutex
	wakeWarn    map[string]time.Time // box -> last stalled-wake warning
	lastCap     map[string]time.Time
	boot        string            // this boot's kernel id; "" turns lost detection off (ADR-297)
	lostWaking  atomic.Bool       // an automatic wake of a lost agent is running (ADR-297)
	disagree    map[string]string // agent -> last status_disagree recorded
	caps        capCache
	lastRecycle time.Time         // last recycle check (ADR-71)
	globs       map[string]string // agent -> resolved session log (WatchPaths)
	globMu      sync.Mutex
	sweep       doneSweep
	dead        deadReaper
	procs       procGuard
	admWatch    admiralWatch
	notices     noticeWatch
	ovRespawned atomic.Int64 // unix nanos of the last overview respawn (ovwatch.go)
}

// Open builds a Fleet on the default socket and ~/.fleet.
func Open() (*Fleet, error) {
	home := logx.Home()
	exe, _ := selfexe.Path()
	f, err := New(tmux.New(Socket), home, exe)
	if f != nil {
		f.BuildGraph = func(ctx context.Context, dir string) bool {
			if !graph.AutoBuild(f.Prefs) {
				return false
			}
			if err := graph.StartBuild(ctx, f.Exe, dir); err != nil {
				logx.For("graphify").Warn("graph build at spawn not started", "dir", dir, "err", err)
				return false
			}
			return true
		}
	}
	return f, err
}

// New builds a Fleet from parts (used by tests).
func New(t *tmux.Client, home, exe string) (*Fleet, error) {
	pr, err := prefs.Load()
	if err != nil {
		// A broken local file must not make fleet unusable; log and carry on.
		logx.For("fleet").Error("config.toml", "err", err)
		pr = nil
	}
	ps, err := tools.LoadWith(home, pr.ToolsDoc())
	if err != nil {
		// Same for tools.toml: hooks and every other command still need to
		// run. The built-in profiles load; fleet doctor and the admiral's
		// tool results name the broken line.
		logx.For("fleet").Error("tools.toml", "err", err)
	}
	return &Fleet{T: t, Store: board.NewStore(home), Home: home, Exe: exe, Profiles: ps, Patterns: status.Load(home), Prefs: pr, Teams: team.NewStore(home), boot: proc.BootID()}, nil
}

// Async makes slow work (today: a done-check, ADR-43) run on its own
// goroutine. A process with a loop that must not stall — the MCP servers and
// the overview — calls it; a one-shot command leaves it alone so the work
// finishes before the process exits, which is also what keeps tests
// deterministic.
func (f *Fleet) Async() { f.Go = func(fn func()) { go fn() } }

// errNotStarting: a queued agent was closed or changed while it was launched.
// DefaultDir is the dir a spawn or adopt with none starts in. Tests point it at
// a temp dir: their own dir is in the fleet checkout, where a spawn would
// make a real worktree and branch (ADR-280).
var DefaultDir = os.Getwd

var errNotStarting = errors.New("no longer starting (closed while launching)")

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)

// validName reports whether name can be an agent name. "user", "admiral" and
// its old name "supervisor" are reserved mailbox names (DESIGN §6.6, §6.7).
func validName(name string) bool {
	return nameRe.MatchString(name) && name != mail.User && name != mail.Admiral && name != mail.LegacySupervisor &&
		!strings.HasPrefix(name, mail.AdmiralPrefix)
}

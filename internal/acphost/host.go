package acphost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/spend"
)

// Config is one host's agent: who it is, what to start and where.
type Config struct {
	Home         string // fleet state dir; "" means logx.Home()
	Name         string
	Dir          string // the agent's working dir; "" means the current dir
	Argv         []string
	Env          []string
	SessionID    string // resume or load this session instead of starting one
	Prompt       string // sent once the session is ready
	OnPromptSent func() // called once Prompt has been handed to the agent
	// OnUserPrompt, when set, is told of each prompt the user types in the
	// pane; held is set when it waits for the running turn (ADR-164). It
	// runs on its own goroutine.
	OnUserPrompt  func(text string, held bool)
	CopilotEvents bool
	MCP           []acp.MCPServer
	// Meta is the _meta sent with session/new, load and resume, for an
	// adapter that takes options there (claude-agent-acp, ADR-99).
	Meta json.RawMessage
	Mode string    // session mode set after new, resume or load; "" sets none
	Out  io.Writer // the pane; nil draws nothing
	In   io.Reader // typed lines; nil reads nothing
	// Model is the model the session must run (ADR-112), set after new,
	// resume or load when the agent names another; "" leaves the agent's.
	Model string
	// Keys reads In as raw key presses (a terminal in raw mode) and keeps
	// an input line at the bottom of Out (ADR-82); off, In is read as lines.
	Keys bool
	// Size is the pane's width and height; nil (or zeros) is 80x24.
	Size func() (int, int)
	// Resized redraws the pane, after SIGWINCH.
	Resized <-chan os.Signal
	// Profile is the fleet profile named in the pane's header; "" shows
	// the command's name.
	Profile string
	// Color is what the pane can show; the zero value (NoTTY) draws plain
	// text without escape sequences.
	Color colorprofile.Profile
	// Takeover, when set, is what Ctrl-T runs: hand the session to the
	// tool's own screen (fleet takeover). It must not block.
	// say prints a line in the pane, for an outcome that comes later.
	Takeover func(say func(string)) error
	// Admiral marks the admiral's host (ADR-227): only a key typed in this
	// pane answers a permission request, never the control socket.
	Admiral bool
	// Bordered is set when tmux's pane border already names the agent and
	// its status: the pane then has no header row of its own.
	Bordered bool
	// Spend reads the session's spend for the usage footer (ADR-151); nil
	// shows only what the agent reports over ACP.
	Spend func(sessionID string) (spend.Spend, bool)
	// Backdrop draws the blurred frosted-glass fleet mark behind the
	// conversation body (ADR-183); Still keeps it as one still frame.
	Backdrop bool
	Still    bool
	BgSeed   uint64
}

// agentConn is the part of *acp.Client the host uses.
type agentConn interface {
	Initialize(ctx context.Context, copilotEvents bool) (acp.InitializeResult, error)
	NewSession(ctx context.Context, cwd string, mcp []acp.MCPServer) (string, error)
	LoadSession(ctx context.Context, id, cwd string, mcp []acp.MCPServer) error
	ResumeSession(ctx context.Context, id, cwd string, mcp []acp.MCPServer) error
	UseMode(ctx context.Context, id, mode string) error
	UseModel(ctx context.Context, id, model string) error
	PromptBlocks(ctx context.Context, id string, blocks []acp.ContentBlock) (acp.PromptResult, error)
	Steer(ctx context.Context, id string, blocks []acp.ContentBlock) (string, error)
	Cancel(id string) error
	CloseSession(ctx context.Context, id string) error
	Done() <-chan struct{}
	Err() error
	Close() error
}

// handler is acp.Handler: what the client calls back.
type handler interface {
	SessionUpdate(n acp.SessionNotification)
	RequestPermission(ctx context.Context, p acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	CopilotEvent(e acp.CopilotEvent)
}

// starter is acp.Start.
type starter func(ctx context.Context, argv []string, dir string, env []string, stderr io.Writer, h handler) (agentConn, *exec.Cmd, error)

// trackState is acp.State.
type trackState struct {
	Status     string
	WaitingFor string
	Event      string
}

// stateTracker is *acp.Tracker: the status state machine.
type stateTracker interface {
	Ready() trackState
	PromptSent() trackState
	PromptDone(r acp.StopReason, err error) trackState
	Update(u acp.SessionUpdate) trackState
	PermissionAsked(p acp.RequestPermissionParams) trackState
	PermissionAnswered(toolCallID string) trackState
	Copilot(e acp.CopilotEvent) trackState
	Exited(err error) trackState
	State() trackState
}

// Timeouts for shutting down: how long session/close and the child's own
// exit may take before the child is killed.
var (
	closeTimeout = 3 * time.Second
	exitTimeout  = 3 * time.Second
)

// Run hosts one ACP agent until it is stopped (OpStop, ctx cancelled: nil)
// or its child exits (an error).
func Run(ctx context.Context, cfg Config) error {
	return run(ctx, cfg, defaultStart, newTracker())
}

type question struct {
	p      acp.RequestPermissionParams
	title  string
	answer chan acp.RequestPermissionResult
}

type host struct {
	cfg   Config
	home  string
	tr    stateTracker
	tx    *transcript
	out   io.Writer
	con   *view // the screen with the input line, when Keys
	bg    context.Context
	stopC chan struct{}
	once  sync.Once
	kick  chan struct{} // re-read the footer's spend now

	mu        sync.Mutex
	conn      agentConn
	sid       string
	caps      acp.AgentCapabilities
	steering  bool // the agent serves acp.MethodSteer (ADR-158)
	ready     bool
	stopping  bool
	exited    bool
	state     trackState
	questions []*question
	replaying bool
	pending   []string          // prompts that came before the session was ready
	queued    []queuedPrompt    // prompts that came while a turn ran (ADR-118)
	inflight  int               // prompts sent and not yet answered
	tookAt    time.Time         // last OpTake: the agent's fleet_wait is polling (ADR-233)
	titles    map[string]string // tool call id → title
	subs      map[string]string // tool call id → the subagent it starts
	plans     planBook          // plans and compactions seen (ADR-229)
	buf       struct {
		kind   string
		replay bool
		text   strings.Builder
	}
}

func run(ctx context.Context, cfg Config, start starter, tr stateTracker) error {
	if cfg.Name == "" || len(cfg.Argv) == 0 {
		return errors.New("acp-host: need a name and a command")
	}
	if cfg.Home == "" {
		cfg.Home = logx.Home()
	}
	if cfg.Dir == "" {
		cfg.Dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cfg.Dir); err == nil {
		cfg.Dir = abs
	}
	log := logx.For("acphost").With("agent", cfg.Name)
	// The socket first: a second host for a live agent must fail before it
	// touches the status file or the transcript.
	ln, err := listen(ctx, SocketPath(cfg.Home, cfg.Name))
	if err != nil {
		return err
	}
	defer ln.Close()
	tx, err := openTranscript(TranscriptPath(cfg.Home, cfg.Name))
	if err != nil {
		return err
	}
	defer tx.close()
	bg, cancelBg := context.WithCancel(context.Background())
	defer cancelBg()
	h := &host{cfg: cfg, home: cfg.Home, tr: tr, tx: tx, out: cfg.Out, bg: bg,
		stopC: make(chan struct{}), kick: make(chan struct{}, 1), titles: map[string]string{}, subs: map[string]string{}}
	if h.out == nil {
		h.out = io.Discard
	}
	if cfg.Keys && cfg.In != nil {
		prof := cfg.Profile
		if prof == "" {
			prof = filepath.Base(cfg.Argv[0])
		}
		h.con = newView(h.out, cfg.Size, cfg.Color, cfg.Name, prof)
		h.con.steers = cfg.Admiral
		if cfg.Bordered {
			// fleet's tmux reports focus changes but not the focus a pane
			// starts with: hints wait for the first focus in.
			h.con.bordered, h.con.focus = true, -1
		}
		if cfg.Backdrop {
			h.con.enableBackdrop(cfg.Still, cfg.BgSeed)
		}
		defer h.con.close()
		h.out = h.con
		if cfg.Resized != nil {
			go func() {
				for range cfg.Resized {
					h.con.redraw()
				}
			}()
		}
	}
	h.mu.Lock()
	h.apply(tr.State())
	h.mu.Unlock()

	go h.serve(ln)

	stderr, err := os.OpenFile(filepath.Join(Dir(cfg.Home), cfg.Name+".stderr"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer stderr.Close()

	conn, cmd, err := start(bg, cfg.Argv, cfg.Dir, cfg.Env, stderr, h)
	if err != nil {
		h.fail(err)
		return fmt.Errorf("acp-host: start %s: %w", cfg.Argv[0], err)
	}
	if m, ok := conn.(interface{ SetSessionMeta(json.RawMessage) }); ok && len(cfg.Meta) > 0 {
		m.SetSessionMeta(cfg.Meta)
	}
	h.mu.Lock()
	h.conn = conn
	h.mu.Unlock()
	exitC := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		<-conn.Done() // acp.Start waits for the child; Err says how it ended
		exitC <- conn.Err()
		close(exited)
	}()
	setupC := make(chan error, 1)
	go func() { setupC <- h.setup() }()
	if cfg.In != nil && cfg.Keys {
		go h.keys(cfg.In)
	} else if cfg.In != nil {
		go h.input(cfg.In)
	}

	for {
		select {
		case <-ctx.Done():
			log.Info("stop", "why", "signal")
			h.shutdown(cmd, exited)
			return nil
		case <-h.stopC:
			log.Info("stop", "why", "request")
			h.shutdown(cmd, exited)
			return nil
		case err := <-setupC:
			if err == nil {
				continue
			}
			select {
			case werr := <-exitC: // the child died during setup
				return h.childExited(werr)
			case <-time.After(200 * time.Millisecond):
			}
			h.fail(err)
			h.shutdown(cmd, exited)
			return fmt.Errorf("acp-host: %w", err)
		case werr := <-exitC:
			return h.childExited(werr)
		}
	}
}

// setup initializes the agent and starts, resumes or loads the session,
// then sends the first prompt.
func (h *host) setup() error {
	c := h.conn
	res, err := c.Initialize(h.bg, h.cfg.CopilotEvents)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if ai := res.AgentInfo; ai != nil {
		logx.For("acphost").Info("initialized", "agent", h.cfg.Name, "server", ai.Name, "version", ai.Version)
	}
	caps := res.AgentCapabilities
	id := h.cfg.SessionID
	var how string
	switch {
	case id != "" && caps.CanResume():
		how = "resumed"
		err = c.ResumeSession(h.bg, id, h.cfg.Dir, h.cfg.MCP)
	case id != "" && caps.CanLoad():
		how = "loaded"
		h.mu.Lock()
		h.replaying = true
		h.mu.Unlock()
		err = c.LoadSession(h.bg, id, h.cfg.Dir, h.cfg.MCP)
		h.mu.Lock()
		h.flush()
		h.replaying = false
		h.mu.Unlock()
	default:
		if id != "" {
			h.mu.Lock()
			h.emit(Entry{Kind: KindError, Text: "agent can't resume or load session " + id + "; starting a new one"}, true)
			h.mu.Unlock()
		}
		how = "new"
		id, err = c.NewSession(h.bg, h.cfg.Dir, h.cfg.MCP)
	}
	if err != nil {
		return fmt.Errorf("session (%s): %w", how, err)
	}
	// Before any prompt: the agent must never run a turn in a mode it
	// wasn't given (ADR-76), so a failure ends the host.
	if h.cfg.Mode != "" {
		if err := c.UseMode(h.bg, id, h.cfg.Mode); err != nil {
			return fmt.Errorf("session mode %s: %w", h.cfg.Mode, err)
		}
	}
	// Likewise the model: never a turn on a model fleet wasn't asked for.
	if err := c.UseModel(h.bg, id, h.cfg.Model); err != nil {
		return fmt.Errorf("session model: %w", err)
	}
	if m, ok := c.(interface{ Models() acp.Models }); ok && h.con != nil {
		h.con.setMeter(func(mt *meter) { mt.setModels(m.Models()) })
	}
	if h.con != nil && h.cfg.Spend != nil {
		go h.meterLoop(id)
	}
	h.mu.Lock()
	h.sid, h.caps, h.ready, h.steering = id, caps, true, res.Steering()
	h.emit(Entry{Kind: KindSession, SessionID: id, Text: how}, true)
	queue := h.pending
	h.pending = nil
	if h.cfg.Prompt != "" {
		queue = append([]string{stripMarks(h.cfg.Prompt)}, queue...)
	}
	if len(queue) == 0 {
		h.apply(h.tr.Ready())
	}
	if len(queue) > 0 { // no idle blip: straight from starting to working
		h.send(queue[0])
		for _, text := range queue[1:] { // one turn at a time
			h.queued = append(h.queued, queuedPrompt{text: text})
		}
		h.showQueue()
	}
	h.mu.Unlock()
	if h.cfg.Prompt != "" && h.cfg.OnPromptSent != nil {
		h.cfg.OnPromptSent()
	}
	return nil
}

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime/pprof"
	"strings"
	"syscall"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/netwatch"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/trust"
	"github.com/sturlabragason/fleet/internal/watch"
)

// cmdWatch runs the status watcher in the foreground: the one process that
// keeps the board, the pane border titles, `fleet ls` and the overview
// agreeing while nobody is looking (DESIGN §7c, ADR-49). `fleet up` starts
// it detached; this command is also how to run it by hand or in a test.
func cmdWatch(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	once := fs.Bool("once", false, "refresh once and exit")
	stop := fs.Bool("stop", false, "ask a running watcher to stop")
	interval := fs.Duration("interval", watch.DefaultInterval, "baseline refresh when no event fires")
	tick := fs.Duration("tick", watch.DefaultTick, "how often event sources are checked")
	probeOnly := fs.Bool("probe", false, "print ok and exit (a rebuilt binary is probed before the watcher re-execs into it)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *probeOnly:
		fmt.Println("ok")
		return nil
	case *stop:
		return stopWatcher(f)
	case *once:
		_, err := f.Refresh()
		return err
	}
	// Our own pid is the watcher re-exec'ing into a rebuilt binary (ADR-62):
	// its heartbeat is still fresh, and treating it as another watcher made
	// the new image exit at once, leaving fleet without one.
	if b, ok := watch.ReadBeat(f.Home); ok && b.PID != os.Getpid() && watch.Live(f.Home, time.Now()) {
		fmt.Printf("a watcher is already running (pid %d, since %s)\n", b.PID, b.Started.Format(time.Kitchen))
		return nil
	}
	// The watcher captures every agent on every pass: with no overview open
	// there is no wall, so "off the wall" would mean every agent and status
	// would lag by OffWallEvery (DESIGN §7a).
	f.OffWallEvery = 0
	f.DrainQueue = true
	// A resident watcher owns the once-a-poll housekeeping -- admiral
	// wakes above all, plus the done sweep, unclaimed done-checks and
	// dead-pane reaping (ADR-51). Without it a report that landed while
	// the admiral was busy stayed queued and was never retried, because
	// the overview skips its own refresh while a watcher is live (ADR-49).
	// `--once` leaves all of it alone: a one-shot must not auto-close an
	// agent, run somebody's done-check or claim a queued spawn it will
	// exit before starting.
	f.Housekeeping = true
	f.Tips = true
	// The one process that renames events.jsonl (ADR-154).
	f.RotateEvents = true
	if netwatch.Enabled() { // outages are held, then resumed (ADR-110)
		f.NetProbe = netwatch.Probe
	}
	// Those done-checks may take minutes; off the loop they cannot stall it.
	f.Async()
	runExtOpen(f)
	// Each refresh's one tmux read is shared, so the overview makes no
	// tmux calls of its own while this watcher is live (ADR-98).
	f.ShareSnapshot = func(s *tmux.Snapshot) {
		if err := watch.WriteSnapshot(f.Home, s); err != nil {
			logx.For("watch").Warn("snapshot", "err", err)
		}
	}
	// The agents of the last good refresh name the session logs to watch,
	// so the board is parsed once a pass, not again for this (ADR-138).
	var agents []*board.Agent
	themes := themeReloader()
	w := &watch.Watcher{
		Home: f.Home,
		Refresh: func() error {
			reloadTheme(f, themes)
			a, err := f.Refresh()
			if err == nil {
				agents = a
			}
			return err
		},
		Paths:    func() []string { return f.WatchPaths(agents) },
		Stop:     func() bool { return !f.T.HasSession(fleet.Session) },
		Interval: *interval,
		Tick:     *tick,
		// A rebuilt bin/fleet takes over this process (ADR-62).
		Exe:    f.Exe,
		Reexec: func() error { return reexecWatcher(f.Exe) },
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	// A new release reaches the tmux server here, not only at `fleet up`:
	// this runs again each time the watcher re-execs into a new binary.
	hotApply(f)
	// A release install upgrades itself; the swap above re-execs us (ADR-114).
	startUpdater(ctx, f)
	// Merged worktrees nobody holds go by themselves (ADR-260).
	startPruner(ctx, f)
	// Bursts start and stop with the user's activity (ADR-271).
	startAutoBurst(ctx, f)
	// The pomodoro announces its phase changes (ADR-286).
	startPomodoro(ctx, f)
	defer startCPUProfile()()
	err := w.Run(ctx)
	if err == nil {
		watch.DropSnapshot(f.Home)
	}
	return err
}

// startCPUProfile writes a CPU profile of this watcher to $FLEET_CPUPROFILE
// until the returned stop runs (ADR-138); with the variable unset it does
// nothing.
func startCPUProfile() func() {
	path := os.Getenv("FLEET_CPUPROFILE")
	if path == "" {
		return func() {}
	}
	fh, err := os.Create(path)
	if err != nil {
		logx.For("watch").Warn("cpu profile", "err", err)
		return func() {}
	}
	if err := pprof.StartCPUProfile(fh); err != nil {
		logx.For("watch").Warn("cpu profile", "err", err)
		_ = fh.Close()
		return func() {}
	}
	return func() {
		pprof.StopCPUProfile()
		_ = fh.Close()
	}
}

// reexecWatcher replaces the watcher with the binary at exe, same pid and
// arguments, once `exe watch --probe` says it runs. A half-written build
// fails the probe and the old code keeps watching. The flock on watch.lock is
// close-on-exec, so the new image claims it again at start.
func reexecWatcher(exe string) error {
	if err := probeBinary(exe); err != nil {
		return err
	}
	return sysx.Exec(exe, os.Args, os.Environ())
}

// probeBinary checks that the binary at exe runs (`exe watch --probe` says
// ok) and was not replaced again meanwhile. A half-written build fails it.
func probeBinary(exe string) error {
	before, err := os.Stat(exe)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "watch", "--probe").Output()
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	if strings.TrimSpace(string(out)) != "ok" {
		return fmt.Errorf("probe said %q", strings.TrimSpace(string(out)))
	}
	if now, err := os.Stat(exe); err != nil || !os.SameFile(now, before) || !now.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("binary changed after the probe")
	}
	return nil
}

// stopWatcher signals a running watcher to exit (it drops its heartbeat on
// the way out, so the next `fleet up` starts a fresh one).
func stopWatcher(f *fleet.Fleet) error {
	// A pid is signalled only while the process still exists: a heartbeat
	// left by a crash names a pid that may since have been recycled. A
	// watcher whose refreshes are failing is still stoppable.
	pid, ok := watch.Running(f.Home)
	if !ok {
		watch.Clear(f.Home)
		fmt.Println("no watcher running")
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := p.Signal(syscall.SIGTERM); err != nil {
		watch.Clear(f.Home)
		fmt.Println("no watcher running")
		return nil //nolint:nilerr // no process to signal means no watcher is running
	}
	fmt.Printf("stopped the watcher (pid %d)\n", pid)
	return nil
}

// startWatcher launches `fleet watch` detached, unless one is already
// running from this binary. A watcher running another binary — deleted or
// replaced by a rebuild, from before watchers re-exec themselves — is stopped
// and replaced, so `fleet up` leaves exactly one watcher on the current code
// (ADR-62). It is best-effort: a fleet without a watcher still works, every
// command just refreshes for itself.
func startWatcher(f *fleet.Fleet) {
	log := logx.For("watch")
	// Running, not Live: a watcher whose refreshes are failing is still the
	// watcher, and a second one would only double the scraping.
	if pid, ok := watch.Running(f.Home); ok {
		if !watch.StaleExe(pid, f.Exe) {
			log.Debug("watcher already running", "pid", pid)
			return
		}
		log.Info("watcher runs an old binary; replacing it", "pid", pid, "exe", f.Exe)
		if err := sysx.Kill(pid, syscall.SIGTERM); err != nil {
			log.Error("stop old watcher", "pid", pid, "err", err)
			return
		}
		if !waitWatcherGone(f.Home, pid, 5*time.Second) {
			log.Error("old watcher did not stop; not starting another", "pid", pid)
			return
		}
	}
	// Detached: the watcher outlives this command, so nothing cancels it.
	cmd := exec.CommandContext(context.Background(), f.Exe, "watch")
	sysx.Detach(cmd)
	cmd.Env = sysx.DropOwner(nil) // the watcher is fleet's, not the agent's that started it
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		log.Error("start watcher", "err", err)
		return
	}
	log.Info("started watcher", "pid", cmd.Process.Pid)
	_ = cmd.Process.Release()
}

// waitWatcherGone waits up to d for watcher pid to stop holding home.
func waitWatcherGone(home string, pid int, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if p, ok := watch.Running(home); !ok || p != pid {
			return true
		}
	}
	return false
}

// hookStdinMax caps what a hook payload may contribute; tools send a small
// JSON object, and the point of reading it is not to block the tool.
const hookStdinMax = 64 << 10

// cmdHook records what an agent's own tool just did:
//
//	fleet hook <event> [--agent NAME] [--waiting-for TEXT] [--no-status]
//
// It writes ~/.fleet/status/<name>.json, which the watcher notices within a
// tick (DESIGN §18 #3, ADR-49), and keeps the agent's subagents from
// SubagentStart/SubagentStop (ADR-99). It is wired in through the per-agent
// plugin dir fleet writes at spawn (ADR-99), so the user's own settings are
// never touched. --no-status keeps the subagents only: an ACP agent's host
// owns its status file. A prompt fleet did not type goes on the agent's
// queue as the user's (ADR-164). A hook fired inside a subagent (its
// payload names one) changes no status. A Stop/agentStop of an agent that holds a task and
// has not reported is blocked once per prompt (ADR-105). A PostToolUse hands
// the agent its unread mail (ADR-350). It never fails loudly: a broken hook must not
// break the agent.
func cmdHook(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	agent := fs.String("agent", os.Getenv("FLEET_AGENT"), "agent name (default $FLEET_AGENT)")
	waiting := fs.String("waiting-for", "", "what the agent waits for, for a prompt event")
	noStatus := fs.Bool("no-status", false, "record subagents only; the agent's ACP host owns its status")
	rest, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet hook <event> [--agent NAME] [--waiting-for TEXT] [--no-status]\nevents: %s",
			strings.Join(status.HookEvents(), ", "))
	}
	ev := rest[0]
	p := hookPayload(os.Stdin)
	now := time.Now()
	sub := status.SubagentEvent(ev)
	s, ok := status.EventState(ev, *waiting, now)
	if !ok && !sub {
		logx.For("status").Debug("unknown hook event", "event", ev, "agent", *agent)
		return nil
	}
	if *agent == "" {
		return fmt.Errorf("no agent name: pass --agent or set FLEET_AGENT")
	}
	if strings.EqualFold(ev, "pretooluse") {
		hookAskPush(f, *agent, p)
	}
	if status.PostToolEvent(ev) && p.AgentID == "" {
		hookMail(f, *agent, p)
	}
	if err := status.RecordSubs(f.Home, *agent, ev, p, now); err != nil {
		logx.For("status").Warn("hook subagents", "agent", *agent, "err", err)
	}
	bg := stopBackground(f, *agent, ev, p, now)
	if status.StopEvent(ev) && p.AgentID == "" && !waitsOnBackground(f, *agent, bg, now) && hookBlockStop(f, *agent, p, now) {
		_, _ = hookOut.Write(status.StopBlockJSON(board.StopReason))
		return nil // the turn goes on: no idle to record
	}
	if sub || *noStatus || p.AgentID != "" {
		return nil
	}
	// An ACP agent's host records the user's prompts itself.
	if status.PromptEvent(ev) {
		f.UserPrompt(*agent, p.Prompt)
	}
	if s, ok = p.Adjust(ev, s); !ok {
		return nil
	}
	s.Background, s.Transcript, s.TranscriptOff = bg.Background, bg.Transcript, bg.TranscriptOff
	if err := status.WriteState(status.StateDir(f.Home), *agent, s); err != nil {
		logx.For("status").Warn("hook state", "agent", *agent, "err", err)
		return nil
	}
	return nil
}

// stopBackground is what a turn's end leaves running in the background
// (ADR-217): read from the transcript on the agent's own Stop, and kept from
// the last state on Claude's idle_prompt notice, which comes a minute later
// while the jobs may still run. Any other event starts afresh.
func stopBackground(f *fleet.Fleet, agent, ev string, p status.Payload, now time.Time) status.State {
	var bg status.State
	switch {
	case p.AgentID != "":
	case status.StopEvent(ev):
		if ids, off := status.BackgroundAt(p.TranscriptPath, now); len(ids) > 0 {
			bg = status.State{Background: ids, Transcript: p.TranscriptPath, TranscriptOff: off}
		}
	case p.IdleNotice():
		if prev, ok := status.ReadState(status.StateDir(f.Home), agent); ok {
			bg = status.State{Background: prev.Background, Transcript: prev.Transcript, TranscriptOff: prev.TranscriptOff}
		}
	}
	return bg
}

// waitsOnBackground reports whether a stopping agent leaves background jobs
// or subagents running: Claude wakes it when they end, so fleet's stop block
// waits for that turn (ADR-217).
func waitsOnBackground(f *fleet.Fleet, agent string, bg status.State, now time.Time) bool {
	if len(bg.Background) > 0 {
		return true
	}
	subs, _ := status.ReadHookSubs(f.Home, agent, now)
	return status.RecentRunning(subs, now) > 0
}

// hookOut is where a hook's decision goes: the tool reads its stdout.
var hookOut io.Writer = os.Stdout

// hookBlockStop decides whether a Stop/agentStop hook blocks the stop because
// the agent owes a report (ADR-105), and records the block so the next stop
// for the same prompt is let through. Anything it can't read or write means
// allow: a hook must never trap an agent in a loop. It runs under
// --no-status too, since only the status write belongs to the ACP host.
func hookBlockStop(f *fleet.Fleet, agent string, p status.Payload, now time.Time) bool {
	a, ok := f.Store.Load().Agents[agent]
	if !ok || p.StopHookActive {
		return false
	}
	at, err := status.StopBlockedAt(f.Home, agent)
	if err != nil {
		logx.For("status").Warn("stop block marker", "agent", agent, "err", err)
		return false
	}
	if !a.BlockStop(now, p.StopHookActive, at) {
		return false
	}
	if err := status.MarkStopBlocked(f.Home, agent, now); err != nil {
		logx.For("status").Warn("stop block marker", "agent", agent, "err", err)
		return false
	}
	logx.For("status").Info("stop blocked: no report", "agent", agent)
	f.Store.AppendEvent(board.Intervention(now, a, board.KindStopBlock, ""))
	return true
}

// hookAskPush makes the tool ask before a shell command whose `git push`
// would run git hooks, naming each hook file, unless the agent is on full
// trust (ADR-257). The question is the tool's own permission prompt, so it
// reaches whoever answers this agent's prompts today. Anything it can't read
// lets the call through to the tool's normal permission flow.
func hookAskPush(f *fleet.Fleet, agent string, p status.Payload) {
	if !strings.Contains(p.Command, "push") || f.FullTrust(agent, p.PermissionMode) {
		return
	}
	dir := p.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hooks := trust.PushHooks(ctx, dir, p.Command)
	if len(hooks) == 0 {
		return
	}
	logx.For("status").Info("push runs git hooks; asking first", "agent", agent, "hooks", len(hooks))
	_, _ = hookOut.Write(status.AskJSON(pushHooksReason(hooks), p.PermissionMode != ""))
}

// pushHooksReason is the question's text: each hook by name and path.
func pushHooksReason(hooks []trust.Hook) string {
	parts := make([]string, len(hooks))
	for i, h := range hooks {
		side := ""
		if h.Remote {
			side = " (receiving repo)"
		}
		parts[i] = h.Name + side + ": " + h.Path
	}
	return "fleet: this git push runs git hooks: " + strings.Join(parts, "; ")
}

// hookPayload reads a tool's hook JSON from r. A terminal stdin is left
// alone so the command does not hang when it is run by hand.
func hookPayload(r *os.File) status.Payload {
	fi, err := r.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return status.Payload{}
	}
	b, err := io.ReadAll(io.LimitReader(r, hookStdinMax))
	if err != nil || len(b) == 0 {
		return status.Payload{}
	}
	return status.ParsePayload(b)
}

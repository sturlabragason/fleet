package fleet

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// The acp driver (DESIGN §7d, ADR-74): the agent's window runs
// `fleet acp-host`, which speaks ACP to the tool and serves a control
// socket. Fleet never reads such an agent's screen: status comes from the
// state file the host writes, the last line and the session id from its
// transcript, and send, answer, park and close go over the socket.

// headless: no tmux (Windows), so every agent runs under acp, opt-in
// profiles such as claude included, and --driver tmux is refused.
var headless = tmux.Headless

// ACPCallTimeout bounds one control call to an agent's host.
var ACPCallTimeout = 5 * time.Second

// driverFor resolves a spawn's driver: the spawn's own choice, else the
// profile's and then the [defaults] driver in config.toml, else the tool
// profile's default (acp for every profile that runs copilot or agy, such
// as claude-copilot; ADR-74 (h), (i)), else tmux. A profile without an ACP
// server refuses the acp driver. An adapter profile (claude, ADR-76) is
// opt-in: [defaults] never moves it.
func (f *Fleet) driverFor(want, profile string) (string, error) {
	d, _, err := f.driverSource(want, profile)
	return d, err
}

// driverSource is driverFor with the layer that decided.
func (f *Fleet) driverSource(want, profile string) (d, src string, err error) {
	if f.Profiles[profile].ACPOptIn() {
		d, src = f.Prefs.ProfileDriver(profile), "[profile."+profile+"] (opt-in profile: [defaults] does not apply)"
	} else if d = f.Prefs.For(profile).Driver; d != "" {
		if f.Prefs.ProfileDriver(profile) == "" {
			src = "[defaults]"
		} else {
			src = "[profile." + profile + "]"
		}
	}
	if want != "" {
		if d = prefs.ParseDriver(want); d == "" {
			return "", "", fmt.Errorf("unknown driver %q (use tmux or acp)", want)
		}
		src = "--driver"
	}
	if d == "" {
		d, src = prefs.ParseDriver(f.Profiles[profile].DefaultDriver()), "tool profile's default"
	}
	if d == "" {
		d, src = prefs.DriverTmux, "built-in"
	}
	if headless && d != prefs.DriverACP {
		if src == "--driver" {
			return "", "", fmt.Errorf("the tmux driver needs tmux, which this system does not have; agents run under --driver acp here")
		}
		d, src = prefs.DriverACP, "no tmux (Windows): every agent runs under acp"
	}
	if d == prefs.DriverACP && !f.Profiles[profile].HasACP() {
		return "", "", fmt.Errorf("profile %s has no ACP server (no acp args in its profile); use --driver tmux", profile)
	}
	return d, src, nil
}

// ExplainDriver is the driver a spawn of profile gets with no --driver and
// the layer that decided it: --driver > [profile.<name>] > [defaults] (not
// for an opt-in profile, ADR-76) > the tool profile > tmux.
func (f *Fleet) ExplainDriver(profile string) prefs.Setting {
	d, src, err := f.driverSource("", profile)
	if err != nil {
		return prefs.Setting{Key: "driver", Value: "refused: " + err.Error(), Source: src}
	}
	return prefs.Setting{Key: "driver", Value: d, Source: src}
}

// boardDriver is the board's Driver value for a driver name.
func boardDriver(d string) string {
	if d == prefs.DriverACP {
		return board.DriverACP
	}
	return ""
}

// isACP reports whether the agent on the board runs under the acp driver.
func (f *Fleet) isACP(name string) bool { return f.Store.Load().Agents[name].ACP() }

// ACPPromptPath is where spawn leaves an acp agent's first prompt for its
// host (--prompt-file): too long for a command line, and kept out of logs.
func ACPPromptPath(home, name string) string { return acphost.PromptPath(home, name) }

// ACPHostOpts are the acp-host options beyond its name and dir.
type ACPHostOpts struct {
	Session       string // resume or load this session
	PromptFile    string
	CopilotEvents bool
	Mode          string   // ACP session mode (ADR-76)
	MCP           string   // peer MCP config for the session (ADR-76)
	Meta          string   // _meta for the session calls (ADR-99)
	UnsetEnv      []string // variables the tool must not inherit (ADR-76)
	Profile       string   // shown in the pane's header (ADR-85)
	Model         string   // the session's model, set over ACP (ADR-112)
	Admiral       bool     // the admiral's host: answers only in the pane (ADR-227)
}

// ACPHostArgv is the command an acp agent's window runs: the host, its
// options, then the tool's ACP argv after "--".
func ACPHostArgv(exe, name, dir string, o ACPHostOpts, tool []string) []string {
	argv := []string{exe, "acp-host", name, "--dir", dir}
	if o.Session != "" {
		argv = append(argv, "--session", o.Session)
	}
	if o.PromptFile != "" {
		argv = append(argv, "--prompt-file", o.PromptFile)
	}
	if o.CopilotEvents {
		argv = append(argv, "--copilot-events")
	}
	if o.Mode != "" {
		argv = append(argv, "--mode", o.Mode)
	}
	if o.MCP != "" {
		argv = append(argv, "--mcp", o.MCP)
	}
	if o.Meta != "" {
		argv = append(argv, "--meta", o.Meta)
	}
	if len(o.UnsetEnv) > 0 {
		argv = append(argv, "--unset-env", strings.Join(o.UnsetEnv, ","))
	}
	if o.Profile != "" {
		argv = append(argv, "--profile", o.Profile)
	}
	if o.Model != "" {
		argv = append(argv, "--model", o.Model)
	}
	if o.Admiral {
		argv = append(argv, "--admiral")
	}
	return append(append(argv, "--"), tool...)
}

// acpSetup is what an acp agent's host takes from its profile beyond the
// tool argv: the profile with its acp env in Env (start puts Env in the
// window), and the host options. For claude (ADR-76) that is the installed
// claude in CLAUDE_CODE_EXECUTABLE, the session mode, peer MCP over the
// session and the inherited secrets to drop.
func (f *Fleet) acpSetup(name, profile string, p tools.Profile, mode string, v tools.Vars) (tools.Profile, ACPHostOpts, error) {
	o := ACPHostOpts{CopilotEvents: copilotEvents(p), UnsetEnv: p.ACPUnsetEnv, Profile: profile, Meta: p.SessionMeta(v)}
	if len(p.ACPEnvVars) > 0 {
		path := ""
		if p.ACPNeedsCommandPath() {
			var err error
			if path, err = commandPath(p.Command); err != nil {
				return p, o, fmt.Errorf("profile %s runs %s under the acp driver, but it is not on PATH: %w", profile, p.Command, err)
			}
		}
		p.Env = p.ACPEnv(path)
	}
	o.Mode = p.ACPSessionMode(mode)
	if p.ACPSessionMCP() {
		_, o.MCP = tools.PeerMCP(f.Exe, name)
	}
	return p, o, nil
}

// commandPath finds cmd as the agent's window would: ~/.local/bin first,
// then PATH (tools.Profile.EnvList).
func commandPath(cmd string) (string, error) {
	if runtime.GOOS == "windows" {
		// No exec bits there; LookPath tries the PATHEXT extensions (.exe, .cmd).
		return exec.LookPath(cmd)
	}
	if strings.Contains(cmd, "/") {
		if fi, err := os.Stat(cmd); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			return "", fmt.Errorf("%s is not an executable", cmd)
		}
		return cmd, nil
	}
	home, _ := os.UserHomeDir()
	for _, d := range append([]string{filepath.Join(home, ".local/bin")}, filepath.SplitList(os.Getenv("PATH"))...) {
		if d == "" {
			continue
		}
		c := filepath.Join(d, cmd)
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("%s not found", cmd)
}

// copilotEvents: the tool sends its own session events once asked to,
// which tell a foreground turn from a subagent's (ADR-254).
func copilotEvents(p tools.Profile) bool { return p.Can(tools.CapSessionEvents) }

// acpMode is the configured mode when the profile knows it under acp.
func acpMode(name, profile string, p tools.Profile, mode string) string {
	if p.HasACPMode(mode) {
		return mode
	}
	logx.For("fleet").Warn("unknown acp mode for profile; ignoring", "agent", name, "profile", profile, "mode", mode)
	return ""
}

// launchACP starts a new acp agent: the host with the tool's ACP argv and
// the first prompt in a file. No paste, mode keys or ready wait: the host
// sends the prompt over ACP once the session is up.
func (f *Fleet) launchACP(name, profile string, p tools.Profile, dir, goal, full string, claimed bool, lvl playbook.Level, ex startExtra) (*board.Agent, error) {
	pr := f.Prefs.For(profile)
	mode := acpMode(name, profile, p, startMode(ex.Mode, pr.Mode, p))
	v := f.launchVars(name, "", p, pr, fenceDir(ex.Worktree, pr.FenceWrites), true)
	ro, err := readOnlyLaunch(name, p, ex.Card, true)
	if err != nil {
		return nil, err
	}
	tool := p.ACPArgv(v, tools.Launch{
		Mode: mode, Context: contextKey(p, lvl, ex.Role.Leader), ReadOnly: ro, Extra: cardArgs(ex.Card, modelExtra(p, ex.Model, pr.ExtraArgs))})
	p, o, err := f.acpSetup(name, profile, p, mode, v)
	if err != nil {
		return nil, err
	}
	f.forgetACP(name)
	pf := ""
	if full != "" {
		pf = ACPPromptPath(f.Home, name)
		if err := os.MkdirAll(filepath.Dir(pf), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(pf, []byte(full), 0o600); err != nil {
			return nil, err
		}
	}
	ex.Driver = board.DriverACP
	o.PromptFile, o.Model = pf, ex.Model
	argv := ACPHostArgv(f.Exe, name, dir, o, tool)
	return f.start(name, profile, p, dir, goal, full, "", argv, claimed, ex)
}

// wakeACPArgv is the window command that resumes a parked acp agent: a new
// host on the session the transcript recorded. It returns the profile to
// start it with (its acp env, see acpSetup).
func (f *Fleet) wakeACPArgv(old *board.Agent, p tools.Profile, ctx string) ([]string, tools.Profile, error) {
	if old.SessionID == "" {
		return nil, p, fmt.Errorf("agent %q has no ACP session id recorded; it can't be resumed", old.Name)
	}
	pr := f.Prefs.For(old.Profile)
	mode := acpMode(old.Name, old.Profile, p, startMode(old.Mode, pr.Mode, p))
	v := f.launchVars(old.Name, "", p, pr, fenceDir(old.Worktree, pr.FenceWrites), true)
	ro, err := readOnlyLaunch(old.Name, p, old.Card, true)
	if err != nil {
		return nil, p, err
	}
	tool := p.ACPArgv(v, tools.Launch{
		Mode: mode, Context: ctx, ReadOnly: ro, Extra: modelExtra(p, old.Model, pr.ExtraArgs)})
	p, o, err := f.acpSetup(old.Name, old.Profile, p, mode, v)
	if err != nil {
		return nil, p, err
	}
	// Prompts an earlier host queued but never sent wait in the prompt file.
	o.Session, o.PromptFile, o.Model = old.SessionID, ACPPromptPath(f.Home, old.Name), old.Model
	if _, err := os.Stat(o.PromptFile); err != nil {
		o.PromptFile = ""
	}
	return ACPHostArgv(f.Exe, old.Name, old.Dir, o, tool), p, nil
}

// forgetACP drops what an earlier agent of this name left behind, so a new
// one never shows its status, line or session.
func (f *Fleet) forgetACP(name string) {
	for _, p := range []string{acphost.TranscriptPath(f.Home, name), ACPPromptPath(f.Home, name)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			logx.For("fleet").Warn("acp: remove stale file", "agent", name, "path", p, "err", err)
		}
	}
	f.forgetHook(name)
}

// acpCall sends one control request to the agent's host.
func (f *Fleet) acpCall(name string, req acphost.Request) (acphost.Response, error) {
	if err := f.refuseSessionLimited(name, req.Op); err != nil {
		return acphost.Response{}, err
	}
	r, err := acphost.Call(f.Home, name, req, ACPCallTimeout)
	if err != nil {
		return r, fmt.Errorf("%s: %w", name, err)
	}
	return r, nil
}

// acpStop asks the host to close the session and exit, before its window is
// killed. A host that is already gone is not an error.
// ACPStopWait bounds how long a stop waits for the host to exit: its
// session/close and child exit timeouts, plus a margin.
var ACPStopWait = 7 * time.Second

func (f *Fleet) acpStop(name string) {
	if _, err := f.acpCall(name, acphost.Request{Op: acphost.OpStop}); err != nil {
		if !errors.Is(err, acphost.ErrNoHost) {
			logx.For("fleet").Warn("acp stop", "agent", name, "err", err)
		}
		return
	}
	// Wait for the host to go, so its session/close completes before the
	// window is killed.
	for end := time.Now().Add(ACPStopWait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := acphost.Call(f.Home, name, acphost.Request{Op: acphost.OpState}, 500*time.Millisecond); errors.Is(err, acphost.ErrNoHost) {
			return
		}
	}
	logx.For("fleet").Warn("acp stop: host still up; killing its window", "agent", name, "after", ACPStopWait)
}

// acpClosingFor is how long a close's mark keeps the reaper off an acp
// agent and other closes off any agent; a close that died midway stops
// shielding it after this.
const acpClosingFor = time.Minute

// claimClosing sets the board's closing mark and reports whether this close
// owns it: not while another close's mark is fresh, so two closes of one
// agent (the plan runner and auto-close both close a reviewer) don't race
// for its pane.
func (f *Fleet) claimClosing(name string, now time.Time) bool {
	own := true
	if err := f.Store.Update(func(b *board.Board) error {
		if a, ok := b.Agents[name]; ok {
			if !a.Closing.IsZero() && now.Sub(a.Closing) < acpClosingFor {
				own = false
				return nil
			}
			a.Closing = now
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("closing mark not saved", "agent", name, "err", err)
	}
	return own
}

// markClosing sets or clears (zero at) the board's closing mark.
func (f *Fleet) markClosing(name string, at time.Time) {
	if err := f.Store.Update(func(b *board.Board) error {
		if a, ok := b.Agents[name]; ok {
			a.Closing = at
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("acp: closing mark not saved", "agent", name, "err", err)
	}
}

// acpSocketMax is the longest control socket path that fits sun_path on
// every platform fleet runs on (104 bytes on darwin, NUL included).
const acpSocketMax = 103

// acpSocketFits refuses an agent whose control socket path is too long to
// listen on, before anything is started.
func acpSocketFits(home, name string) error {
	if p := acphost.SocketPath(home, name); len(p) > acpSocketMax {
		return fmt.Errorf("acp socket path %s is %d bytes, over the %d a unix socket allows: use a shorter agent name or FLEET_HOME", p, len(p), acpSocketMax)
	}
	return nil
}

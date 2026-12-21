// Package prefs reads the local, never-committed spawn preferences from
// $XDG_CONFIG_HOME/fleet/config.toml (default ~/.config/fleet/config.toml,
// FLEET_CONFIG overrides the whole path). Repo defaults stay neutral: without
// the file fleet spawns in whatever mode the tool itself defaults to.
package prefs

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/status"
)

// DefaultReadyTimeout is how long spawn waits for a TUI to accept input.
// Spawn is synchronous for up to this long, including the MCP `fleet_spawn`
// tool call, so it is kept comfortably under a typical MCP client tool
// timeout rather than at the 30s mark.
const DefaultReadyTimeout = 15 * time.Second

// Spawn holds the effective preferences for one profile.
type Spawn struct {
	Mode         string        // "" = leave the tool's default
	AutoSubmit   bool          // press Enter after a pasted prompt
	ReadyTimeout time.Duration // how long to wait for the TUI
	ExtraArgs    []string      // appended to the launch argv
	// AutoCloseDone closes an agent that reports done with a clean, merged
	// work tree (DESIGN §6.7).
	AutoCloseDone bool
	// AutoCloseIdle, with AutoCloseDone, closes a done agent that has sat
	// idle this long once its work passes the auto-close check (0 = off).
	AutoCloseIdle time.Duration
	// Env is added to the agent pane's environment, over the profile's own
	// env. [profile.<name>] keys override [defaults] keys one by one.
	Env map[string]string
	// Playbook prepends the fleet worker playbook to a spawn's first prompt
	// (DESIGN §4, ADR-22).
	Playbook bool
	// DeadPaneGrace is how long a crashed agent's dead pane stays before it
	// is closed (DESIGN §6.7, ADR-33): 0 = at once, GraceOff = never.
	DeadPaneGrace time.Duration
	// Worktree gives a spawn into a git repo its own worktree and branch
	// (DESIGN §4, ADR-39). false spawns straight into the dir.
	Worktree bool
	// StuckAfter is how long a working pane may stay unchanged before the
	// agent counts as stuck (DESIGN §4, ADR-45); 0 = that trigger is off.
	// The same-error-twice trigger is always on and is not timed.
	StuckAfter time.Duration
	// StuckAction is what fleet does to a stuck agent besides labelling it
	// and telling the admiral: StuckNone (the default) or StuckInterrupt,
	// which sends Escape once per episode.
	StuckAction string
	// AutoTrust pre-marks the dir an agent starts in as trusted in the
	// tool's own config, so its "do you trust this folder?" dialog never
	// appears (DESIGN §4, ADR-47). false leaves the tool to ask.
	AutoTrust bool
	// FenceWrites limits a Claude agent in a fleet worktree to writing in
	// that worktree's <repo>.wt/ dir with its file tools
	// (permissions.blockWritesOutsideWorkingDirectories, ADR-79). Shell,
	// MCP and hooks are not fenced. false leaves Claude's own settings.
	FenceWrites bool
	// KeepMCP names user-global MCP servers a worker keeps; the rest are
	// switched off at spawn (ADR-91). [profile.<name>] replaces [defaults].
	KeepMCP []string
	// Driver is how fleet runs the agent: DriverTmux (the tool's TUI in a
	// pane, read from the screen) or DriverACP (the tool's ACP server under
	// `fleet acp-host`, DESIGN §7d, ADR-74). Empty = not set in config.toml:
	// the tool profile's own default decides.
	Driver string
}

// Drivers for driver = "...". Any other value leaves the driver unchanged,
// so a typo never switches an agent to a driver nobody asked for.
const (
	DriverTmux = "tmux"
	DriverACP  = "acp"
)

// ParseDriver returns the canonical driver name for s, or "" when s names
// none.
func ParseDriver(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case DriverTmux:
		return DriverTmux
	case DriverACP:
		return DriverACP
	}
	return ""
}

// Stuck actions for stuck_action: tell the admiral only (the default), or
// send Escape to the pane as well. Fleet never kills or parks an agent for
// being stuck (ADR-45).
const (
	StuckNone      = "none"
	StuckInterrupt = "interrupt"
)

// GraceOff is DeadPaneGrace for dead_pane_grace = "off".
const GraceOff time.Duration = -1

// DefaultDeadPaneGrace is dead_pane_grace when unset.
const DefaultDeadPaneGrace = 5 * time.Minute

// Neutral is the built-in default: no mode, auto-submit, DefaultReadyTimeout,
// worker playbook on, DefaultDeadPaneGrace, a worktree per agent, auto-trust,
// the stuck rule's default timeout and no action on stuck.
func Neutral() Spawn {
	return Spawn{AutoSubmit: true, ReadyTimeout: DefaultReadyTimeout, Playbook: true, DeadPaneGrace: DefaultDeadPaneGrace, Worktree: true, AutoTrust: true, FenceWrites: true, StuckAfter: status.DefaultStuckAfter, StuckAction: StuckNone}
}

// DefaultMaxWorking caps how many agents may be working at once before new
// spawns queue (DESIGN §7a). 0 in config.toml turns the cap off.
const DefaultMaxWorking = 4

// DefaultMaxErrands is [defaults] max_errands: the slots light agents with
// no worktree get beside max_working, so an errand never queues behind
// long work (ADR-263). 0 puts errands back under max_working.
const DefaultMaxErrands = 2

// Prefs is a loaded config file.
type Prefs struct {
	Path         string // file it came from (may not exist)
	defaults     Spawn
	profiles     map[string]map[string]conf.Value
	maxWorking   int
	maxErrands   int
	workingAuto  int // [defaults] max_working_auto: the adaptive cap's ceiling, 0 = off (ADR-273)
	theme        string
	ui           UI // [ui]: the ghost style switch (ADR-342)
	still        bool
	landSound    string // [defaults] landing_sound: the file to play, "" = off (ADR-247)
	profile      string
	ctxProfiles  map[string]string
	fallback     []string
	admiral      string
	admiralMax   int
	admiralDrv   string
	admiralRC    []string // [admiral] remote_control: admiral names, "*" = all (ADR-309)
	agentMail    string
	noHookMail   bool
	summary      Summary
	memory       Memory
	squad        Squad
	exec         Exec
	integrations map[string]Integration
	ext          map[string]Integration
	recycle      Recycle
	resurface    time.Duration
	usage        map[string]conf.Value
	burn         Burn
	accounts     map[string]Account
	stray        []string // keys above the first [section]: nothing reads them
}

// AdmiralProfile is [admiral] profile: the admiral's tool profile when no
// flag, env or last choice names one (DESIGN §6.10). "" = unset.
func (p *Prefs) AdmiralProfile() string {
	if p == nil {
		return ""
	}
	return p.admiral
}

// AdmiralDriver is [admiral] driver: DriverACP runs the admiral's tool
// under `fleet acp-host` (ADR-227); "" (unset, "tmux" or a typo) keeps the
// tool's own screen in the pane.
func (p *Prefs) AdmiralDriver() string {
	if p == nil {
		return ""
	}
	return p.admiralDrv
}

// DefaultAdmiralMax is [admiral] max: how many admirals one fleet may run,
// main included (DESIGN §6.12).
const DefaultAdmiralMax = 3

// MaxAdmirals is the most [admiral] max may ask for: the palette has three
// admiral colour slots (main and two more).
const MaxAdmirals = 3

// AdmiralMax is [admiral] max, DefaultAdmiralMax when unset.
func (p *Prefs) AdmiralMax() int {
	if p == nil || p.admiralMax == 0 {
		return DefaultAdmiralMax
	}
	return min(p.admiralMax, MaxAdmirals)
}

// MaxWorking is [defaults] max_working: the working-agent cap, 0 = no cap.
func (p *Prefs) MaxWorking() int {
	if p == nil {
		return DefaultMaxWorking
	}
	return p.maxWorking
}

// MaxErrands is [defaults] max_errands: the errand slots, 0 = errands
// share max_working.
func (p *Prefs) MaxErrands() int {
	if p == nil {
		return DefaultMaxErrands
	}
	return p.maxErrands
}

// MaxWorkingAuto is [defaults] max_working_auto: the hard ceiling of the
// adaptive working cap (ADR-273); 0, the default, leaves max_working fixed.
func (p *Prefs) MaxWorkingAuto() int {
	if p == nil {
		return 0
	}
	return p.workingAuto
}

// Stray says which keys sit above the first [section], where fleet reads
// none (a top-level theme = is the usual slip), "" when there are none.
func (p *Prefs) Stray() string {
	if p == nil || len(p.stray) == 0 {
		return ""
	}
	return fmt.Sprintf("config.toml: %s outside any [section] is ignored; theme and the spawn defaults go under [defaults]", strings.Join(p.stray, ", "))
}

// Animation is [defaults] animation: false asks for a still start-up banner
// (reduced motion, ADR-171). Unset is true.
func (p *Prefs) Animation() bool { return p == nil || !p.still }

// DefaultLandingSound is what landing_sound = true plays (ADR-247).
const DefaultLandingSound = "/usr/share/sounds/freedesktop/stereo/complete.oga"

// LandingSound is [defaults] landing_sound: the sound file the overview
// plays when an agent's work lands, "" when off (the default; ADR-247).
func (p *Prefs) LandingSound() string {
	if p == nil {
		return ""
	}
	return p.landSound
}

// landingSound reads landing_sound: true is the default file, a string is
// a file, false or unset is off.
func landingSound(sec map[string]conf.Value) string {
	if v, ok := conf.Bool(sec, "landing_sound"); ok {
		if v {
			return DefaultLandingSound
		}
		return ""
	}
	return strings.TrimSpace(conf.Str(sec, "landing_sound"))
}

// DefaultProfile is [defaults] profile: the tool profile a fleet_spawn or
// fleet_squad_spawn uses when the call names none. "" = unset, the call
// must name one.
func (p *Prefs) DefaultProfile() string {
	if p == nil {
		return ""
	}
	return p.profile
}

// ContextProfile is [defaults] context_profiles for a task context: the
// profile that replaces DefaultProfile in that context's dirs, "" = none
// (ADR-353).
func (p *Prefs) ContextProfile(ctx string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(p.ctxProfiles[ctx])
}

// DefaultFallback is [defaults] fallback: the profiles a spawn that got
// DefaultProfile moves to, in order, while that profile's account is held.
func (p *Prefs) DefaultFallback() []string {
	if p == nil {
		return nil
	}
	return p.fallback
}

// Load reads the config file. A missing file is not an error.
func Load() (*Prefs, error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p := &Prefs{Path: path, defaults: Neutral(), profiles: map[string]map[string]conf.Value{}, maxWorking: DefaultMaxWorking, maxErrands: DefaultMaxErrands, summary: DefaultSummary(), memory: DefaultMemory(), squad: DefaultSquad(), recycle: DefaultRecycle(), resurface: DefaultResurface, burn: DefaultBurn()}
	p.stray = slices.Sorted(maps.Keys(d[""]))
	if sec, ok := d["defaults"]; ok {
		p.defaults = applySpawn(p.defaults, sec)
		if v := conf.Str(sec, "max_working"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s: max_working %q: want a whole number >= 0", path, v)
			}
			p.maxWorking = n
		}
		if v := conf.Str(sec, "max_errands"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s: max_errands %q: want a whole number >= 0", path, v)
			}
			p.maxErrands = n
		}
		if v := conf.Str(sec, "max_working_auto"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s: max_working_auto %q: want a whole number >= 0", path, v)
			}
			p.workingAuto = n
		}
		p.theme = strings.TrimSpace(conf.Str(sec, "theme"))
		if v, ok := conf.Bool(sec, "animation"); ok {
			p.still = !v
		}
		p.landSound = landingSound(sec)
		p.profile = strings.TrimSpace(conf.Str(sec, "profile"))
		p.ctxProfiles = conf.Map(sec, "context_profiles")
		p.fallback = conf.List(sec, "fallback")
		if v, ok := conf.Bool(sec, "hook_mail"); ok {
			p.noHookMail = !v
		}
		if p.agentMail, err = parseAgentMail(sec); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if p.recycle, err = applyRecycle(p.recycle, sec, path); err != nil {
			return nil, err
		}
	}
	if sec, ok := d["summary"]; ok {
		p.summary = applySummary(p.summary, sec)
	}
	if sec, ok := d["memory"]; ok {
		if p.memory, err = applyMemory(p.memory, sec, path); err != nil {
			return nil, err
		}
	}
	if sec, ok := d["reports"]; ok {
		if p.resurface, err = applyReports(p.resurface, sec, path); err != nil {
			return nil, err
		}
	}
	if sec, ok := d["exec"]; ok {
		p.exec = applyExec(sec)
	}
	if sec, ok := d["squad"]; ok {
		if p.squad, err = applySquad(p.squad, sec, path); err != nil {
			return nil, err
		}
	}
	if sec, ok := d["admiral"]; ok {
		p.admiral = strings.TrimSpace(conf.Str(sec, "profile"))
		p.admiralRC = applyRemoteControl(sec)
		if ParseDriver(conf.Str(sec, "driver")) == DriverACP {
			p.admiralDrv = DriverACP
		}
		if v := strings.TrimSpace(conf.Str(sec, "max")); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("%s: [admiral] max %q: want a whole number >= 1", path, v)
			}
			p.admiralMax = min(n, MaxAdmirals)
		}
	}
	if sec, ok := d["burn"]; ok {
		if p.burn, err = applyBurn(p.burn, sec, path); err != nil {
			return nil, err
		}
	}
	if p.ui, err = applyUI(d["ui"], path); err != nil {
		return nil, err
	}
	p.usage = d["usage"]
	for name, sec := range d {
		if n, ok := strings.CutPrefix(name, "burn."); ok && n != "" {
			bp, err := applyBurnProfile(sec, path, n)
			if err != nil {
				return nil, err
			}
			p.burn.PerProfile[n] = bp
		}
		if n, ok := strings.CutPrefix(name, "account."); ok && n != "" {
			ac, err := applyAccount(sec, path, n)
			if err != nil {
				return nil, err
			}
			if p.accounts == nil {
				p.accounts = map[string]Account{}
			}
			p.accounts[n] = ac
		}
		if n, ok := strings.CutPrefix(name, "profile."); ok && n != "" {
			p.profiles[n] = sec
		}
		if n, ok := strings.CutPrefix(name, "integrations."); ok && n != "" {
			if p.integrations == nil {
				p.integrations = map[string]Integration{}
			}
			p.integrations[n] = applyIntegration(sec)
		}
		if n, ok := strings.CutPrefix(name, "ext."); ok && n != "" {
			if p.ext == nil {
				p.ext = map[string]Integration{}
			}
			p.ext[n] = applyExt(sec)
		}
	}
	return p, nil
}

// For returns the effective preferences for a profile:
// [profile.<name>] > [defaults] > built-in.
func (p *Prefs) For(profile string) Spawn {
	if p == nil {
		return Neutral()
	}
	s := p.defaults
	if sec, ok := p.profiles[profile]; ok {
		s = applySpawn(s, sec)
	}
	return s
}

// ProfileDriver is the driver the [profile.<name>] section sets, "" when
// it sets none: [defaults] left out, for opt-in profiles (ADR-76).
func (p *Prefs) ProfileDriver(profile string) string {
	if p == nil {
		return ""
	}
	v, _ := p.profiles[profile]["driver"].(string)
	return ParseDriver(v)
}

// ToolsDoc returns the [profile.<name>] sections re-keyed to profile names, so
// tools.LoadWith can use them as a third profile override layer.
func (p *Prefs) ToolsDoc() conf.Doc {
	if p == nil {
		return nil
	}
	d := conf.Doc{}
	maps.Copy(d, p.profiles)
	return d
}

func applySpawn(s Spawn, sec map[string]conf.Value) Spawn {
	if v, ok := sec["mode"]; ok {
		s.Mode, _ = v.(string)
	}
	if v, ok := conf.Bool(sec, "auto_submit"); ok {
		s.AutoSubmit = v
	}
	if v, ok := conf.Bool(sec, "auto_close_done"); ok {
		s.AutoCloseDone = v
	}
	if v, ok := conf.Dur(sec, "auto_close_idle"); ok && v >= 0 {
		s.AutoCloseIdle = v
	}
	if v, ok := sec["dead_pane_grace"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "off") {
		s.DeadPaneGrace = GraceOff
	} else if v, ok := conf.Dur(sec, "dead_pane_grace"); ok && v >= 0 {
		s.DeadPaneGrace = v
	}
	if v, ok := conf.Bool(sec, "playbook"); ok {
		s.Playbook = v
	}
	if v, ok := conf.Bool(sec, "worktree"); ok {
		s.Worktree = v
	}
	if v, ok := sec["stuck_after"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "off") {
		s.StuckAfter = 0
	} else if v, ok := conf.Dur(sec, "stuck_after"); ok && v > 0 {
		s.StuckAfter = v
	}
	// A value that is not "interrupt" means none, so a typo can never start
	// pressing keys in an agent's pane.
	if v, ok := sec["stuck_action"].(string); ok {
		if strings.EqualFold(strings.TrimSpace(v), StuckInterrupt) {
			s.StuckAction = StuckInterrupt
		} else {
			s.StuckAction = StuckNone
		}
	}
	if v, ok := sec["driver"].(string); ok {
		if d := ParseDriver(v); d != "" {
			s.Driver = d
		}
	}
	if v, ok := conf.Bool(sec, "auto_trust"); ok {
		s.AutoTrust = v
	}
	if v, ok := conf.Bool(sec, "fence_writes"); ok {
		s.FenceWrites = v
	}
	if v, ok := conf.Dur(sec, "ready_timeout"); ok && v > 0 {
		s.ReadyTimeout = v
	}
	if v, ok := sec["extra_args"]; ok {
		s.ExtraArgs, _ = v.([]string)
	}
	if v, ok := sec["keep_mcp"]; ok {
		s.KeepMCP, _ = v.([]string)
	}
	if m := conf.Map(sec, "env"); len(m) > 0 {
		env := make(map[string]string, len(s.Env)+len(m))
		maps.Copy(env, s.Env)
		maps.Copy(env, m)
		s.Env = env
	}
	return s
}

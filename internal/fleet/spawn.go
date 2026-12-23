package fleet

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// SpawnOpts are the per-spawn overrides of the config file. A nil field
// leaves the profile's `config.toml` setting alone.
type SpawnOpts struct {
	// Worktree overrides [defaults]/[profile.<name>] worktree: the agent
	// gets its own git worktree, or works straight in dir (DESIGN §4).
	Worktree *bool
	// Card is the task card: goal, done-check and result file (ADR-43).
	// nil = no card, and the spawn behaves as it did before cards.
	Card *board.Card
	// Role is the agent's place in the hierarchy (ADR-53): a leader of its
	// own squad, a member of one, or neither (the zero value).
	Role Role
	// Effort is the worker playbook's level: light, standard or pro
	// (ADR-57). "" picks the default for the spawn: pro with a worktree,
	// light without one.
	Effort string
	// Driver is "tmux" or "acp" (DESIGN §7d, ADR-74); "" takes the
	// profile's driver from config.toml, else tmux.
	Driver string
	// Model is the model the agent runs (ADR-112): any id the profile's
	// tool offers. "" is the profile's (Opus for the built-in Copilot and
	// Claude profiles). A profile whose tool has no model flag refuses one,
	// and so does a tool that lists its models without this one.
	Model string
	// Mode is the starting mode ("autopilot", "interactive"): one the
	// profile knows for its driver. "" is config.toml's, else the profile's
	// default_mode. The board keeps it, so wake starts the same mode.
	Mode string
	// Place is where the agent goes in the spawn queue if it queues
	// (QueuePlaces, ADR-269); "" is the end, first come first served.
	Place string
}

// Spawn starts an agent in its own hidden window, with the config file's
// spawn settings.
func (f *Fleet) Spawn(name, profile, dir, prompt string) (*board.Agent, error) {
	return f.SpawnWith(SpawnOpts{}, name, profile, dir, prompt)
}

// SpawnWith is Spawn with per-spawn overrides (the CLI flags and the
// fleet_spawn MCP arguments).
func (f *Fleet) SpawnWith(o SpawnOpts, name, profile, dir, prompt string) (*board.Agent, error) {
	if !validName(name) {
		return nil, fmt.Errorf("bad name %q", name)
	}
	if _, ok := f.Profiles[profile]; !ok {
		return nil, fmt.Errorf("unknown profile %q (have %v)", profile, tools.Names(f.Profiles))
	}
	if err := f.checkNew(name); err != nil {
		return nil, err
	}
	dir, err := f.spawnDir(name, dir)
	if err != nil {
		return nil, err
	}
	if err := f.checkAccountScope(profile, dir); err != nil {
		return nil, err
	}
	wt := f.Prefs.For(profile).Worktree
	if o.Worktree != nil {
		wt = *o.Worktree
	}
	if err := normalizeOpts(&o, wt); err != nil {
		return nil, err
	}
	driver, err := f.checkSpawnTool(o, name, profile)
	if err != nil {
		return nil, err
	}
	card := NormalizeCard(o.Card)
	if err := burnWindowRefusal(name, card, time.Now()); err != nil {
		f.burnRefused(name, profile, err)
		return nil, err
	}
	if _, err := readOnlyLaunch(name, f.Profiles[profile], card, driver == prefs.DriverACP); err != nil {
		return nil, err
	}
	if err := f.checkRole(name, o.Role); err != nil {
		return nil, err
	}
	if o.Role.Leader {
		f.MakeLeader(name)
	}
	a, err := f.enqueue(name, profile, dir, prompt, wt, card, o.Role, o.Effort, driver, o.Model, o.Mode)
	if errors.Is(err, errBurnNoQueue) {
		f.burnRefused(name, profile, err)
	}
	if a == nil && err == nil {
		// The busy count and the launch are not one critical section, so two
		// concurrent spawns can both see the last free slot: the cap is
		// best-effort and may be exceeded by one per racing spawn.
		a, err = f.launch(name, profile, dir, prompt, false, wt, card, o.Role, o.Effort, driver, o.Model, o.Mode)
	}
	if a != nil && err == nil && o.Place != "" && a.Status == string(status.Queued) {
		f.placeQueued(a, o.Place)
	}
	if err == nil {
		f.sessionOpen(a)
	}
	return a, err
}

// checkNew refuses a spawn under the name of an agent that is still around.
func (f *Fleet) checkNew(name string) error {
	old, exists := f.Store.Load().Agents[name]
	if !exists {
		return nil
	}
	if status.Asleep(old.Status) {
		return fmt.Errorf("agent %q is %s; resume it with fleet wake %s, or close it first", name, old.Status, name)
	}
	if pending(old.Status) || f.paneOf(name) != "" {
		return fmt.Errorf("agent %q already exists", name)
	}
	return nil
}

// spawnDir resolves the dir an agent starts in: the default when none is
// given, absolute, existing, and never the home directory.
func (f *Fleet) spawnDir(name, dir string) (string, error) {
	if dir == "" {
		dir, _ = DefaultDir()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := checkDir(dir); err != nil {
		return "", err
	}
	// Never start an agent in the home directory (ADR-47); do it before the
	// queue so a queued agent remembers where it will really start.
	dir, _ = f.safeDir(name, dir)
	return dir, nil
}

// normalizeOpts checks and canonicalises the effort, queue place and model
// of a spawn, and marks it an errand. wt is whether it gets a worktree.
func normalizeOpts(o *SpawnOpts, wt bool) error {
	if o.Effort != "" {
		l, err := playbook.ParseLevel(o.Effort)
		if err != nil {
			return err
		}
		o.Effort = string(l) // the board keeps the canonical name, not "PRO"
	}
	if o.Place != "" {
		if _, err := parseQueuePlace(o.Place); err != nil {
			return err
		}
	}
	// Only a spawn that names effort light is an errand (ADR-263): a plain
	// no-worktree spawn defaults to light too, but may be long work.
	o.Role.Errand = !wt && o.Effort == string(playbook.Light)
	o.Model = strings.TrimSpace(o.Model)
	return nil
}

// checkSpawnTool checks the profile's model, driver and command for a
// spawn and returns the driver it runs under.
func (f *Fleet) checkSpawnTool(o SpawnOpts, name, profile string) (string, error) {
	if _, err := f.pickModel(profile, f.Profiles[profile], o.Model); err != nil {
		return "", err
	}
	driver, err := f.driverFor(o.Driver, profile)
	if err != nil {
		return "", err
	}
	if err := f.CheckCommand(profile, f.Profiles[profile], driver); err != nil {
		return "", err
	}
	if o.Model != "" {
		if err := f.checkModel(profile, f.Profiles[profile], o.Model); err != nil {
			f.Store.AppendEvent(board.Intervention(time.Now(), &board.Agent{Name: name, Profile: profile, Model: o.Model}, board.KindModelRefused, ""))
			return "", err
		}
	}
	if err := checkMode(f.Profiles[profile], profile, o.Mode, driver == prefs.DriverACP); err != nil {
		return "", err
	}
	if driver == prefs.DriverACP {
		if err := acpSocketFits(f.Home, name); err != nil {
			return "", err
		}
	}
	return driver, nil
}

// checkMode refuses a spawn mode the profile has no args or keys for.
func checkMode(p tools.Profile, profile, mode string, acp bool) error {
	ok := p.HasMode(mode)
	if acp {
		ok = p.HasACPMode(mode)
	}
	if !ok {
		return fmt.Errorf("profile %q has no mode %q", profile, mode)
	}
	return nil
}

// agentWorktree gives the agent its own worktree and branch for a spawn into
// a git repo (DESIGN §4, ADR-39). A dir outside git simply has none. When git
// refuses (no commit yet, the branch is checked out elsewhere), the spawn
// falls back to dir with a logged warning rather than failing: a usable agent
// in a shared checkout beats no agent at all. inRepo says the dir was a git
// repo whatever came of the worktree, which is what makes it a code task for
// the playbook level (ADR-57).
func (f *Fleet) agentWorktree(name, dir string) (w *board.Worktree, inRepo bool) {
	log := logx.For("fleet")
	got, err := worktree.Create(dir, name)
	switch {
	case errors.Is(err, worktree.ErrNoRepo):
		log.Debug("no worktree: not a git repo", "agent", name, "dir", dir)
		return nil, false
	case err != nil:
		log.Warn("worktree failed; spawning in the dir itself", "agent", name, "dir", dir, "err", err)
		return nil, true
	}
	log.Info("worktree", "agent", name, "path", got.Path, "branch", got.Branch)
	return &board.Worktree{Path: got.Path, Branch: got.Branch, Repo: got.Repo}, true
}

// effortLevel resolves a spawn's effort argument to a playbook level: what
// the spawn asked for, else the default for whether this is a code task with
// a worktree of its own (ADR-57). An unparseable value cannot reach here from
// SpawnWith, so a stale board entry simply falls back to the default.
func effortLevel(effort string, code bool) playbook.Level {
	if effort != "" {
		if l, err := playbook.ParseLevel(effort); err == nil {
			return l
		}
		logx.For("fleet").Warn("unknown effort; using the default", "effort", effort)
	}
	return playbook.DefaultLevel(code)
}

// withWorkerEnv adds the profile's worker_env to its env for an agent that
// neither leads a squad nor talks to the user directly. p.Env is copied,
// not changed: it is shared with every agent of the profile.
func withWorkerEnv(p tools.Profile, r Role) tools.Profile {
	if r.Leader || r.Interactive || len(p.WorkerEnv) == 0 {
		return p
	}
	env := make(map[string]string, len(p.Env)+len(p.WorkerEnv))
	maps.Copy(env, p.Env)
	maps.Copy(env, p.WorkerEnv)
	p.Env = env
	return p
}

// contextKey picks the profile's ContextArgs entry for an agent (ADR-60): a
// leader's own entry when the profile has one, else its effort level.
func contextKey(p tools.Profile, lvl playbook.Level, leader bool) string {
	if _, ok := p.ContextArgs["leader"]; ok && leader {
		return "leader"
	}
	return string(lvl)
}

package fleet

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/browser"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/rmguard"
	"github.com/sturlabragason/fleet/internal/runs"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/tools"
)

// launch builds the argv for a profile and starts it: the real start behind
// Spawn and the queue drain. The first prompt is built here only. claimed is
// true for a queued agent the drain marked starting (see start). wantWT asks
// for the agent's own git worktree; the playbook and the baseline are then
// read from that worktree, not from the spawn dir. card is the task card
// (ADR-43): it goes on the board and its block is appended to the prompt.
func (f *Fleet) launch(name, profile, dir, prompt string, claimed, wantWT bool, card *board.Card, role Role, effort, driver, model, mode string) (*board.Agent, error) {
	p, ok := f.Profiles[profile]
	if !ok {
		return nil, fmt.Errorf("unknown profile %q (have %v)", profile, tools.Names(f.Profiles))
	}
	ex := startExtra{NoWorktree: !wantWT, Role: role, Effort: effort, Mode: mode}
	// code is "the agent works on a git repo of its own": a worktree was
	// asked for and the dir is one. It is what picks the playbook level when
	// the spawn did not (ADR-57), so a worktree git refused still gets the
	// full process — that is the shared checkout where it matters most.
	code := false
	if wantWT {
		var inRepo bool
		ex.Worktree, inRepo = f.agentWorktree(name, dir)
		code = inRepo
		if ex.Worktree != nil {
			dir = ex.Worktree.Path
		}
	}
	// A review-only agent (fleet burn) runs unattended: no branch of its own
	// means its work would land in the user's checkout, unreviewed.
	if ex.Worktree == nil && card != nil && slices.Contains(card.May, ReviewOnly) {
		return nil, fmt.Errorf("%s is review-only and needs its own git worktree in %s", name, dir)
	}
	if err := spawnPreflight(name, dir); err != nil {
		return nil, err
	}
	// The dir is final: the repo there may give the card its done-check
	// (ADR-202). Only now is it known whether the agent shares its dir,
	// which decides its default result file.
	// A spawn without a task (no prompt, or the user drives it) owes no
	// report, so it gets no card of its own from the repo.
	if card != nil || (prompt != "" && !role.Interactive) {
		card = RepoCheck(card, dir)
	}
	card = ResultFor(card, name, ex.Worktree != nil)
	ex.Card = card
	// The board records the level actually used, so wake can give the
	// resumed process the same context args (ADR-60).
	lvl := effortLevel(effort, code)
	ex.Effort = string(lvl)
	// The board records the model so wake starts the same one (ADR-100).
	p, m, err := f.withModel(profile, p, model)
	if err != nil {
		return nil, err
	}
	ex.Model = m
	p = withWorkerEnv(p, role)
	acp := driver == prefs.DriverACP
	ro, err := readOnlyLaunch(name, p, card, acp)
	if err != nil {
		return nil, err
	}
	// The dir is final here (worktree or not), so this is the last moment
	// before the tool reads it: pre-answer its trust dialog (ADR-47). An
	// ACP server shows no dialog, but may still read the trust (vibe-acp
	// loads no project config or AGENTS.md in an untrusted dir).
	marked := f.TrustDir(profile, p, dir) || acp
	id := ""
	if len(p.LaunchID) > 0 {
		id = tools.NewUUID()
	}
	pr := f.Prefs.For(profile)
	pr.ExtraArgs = modelExtra(p, ex.Model, pr.ExtraArgs)
	pr.ExtraArgs = cardArgs(card, pr.ExtraArgs)
	pr.Mode = f.modeFor(name, profile, p, startMode(mode, pr.Mode, p))
	full := f.firstPrompt(name, dir, prompt, p, pr, lvl, role, card, &ex)
	if acp {
		ex.Base = Baseline(dir)
		return f.launchACP(name, profile, p, dir, prompt, full, claimed, lvl, ex)
	}
	argv, file, embedded := f.launchArgv(name, p, f.launchVars(name, id, p, pr, fenceDir(ex.Worktree, pr.FenceWrites), false),
		tools.Launch{Mode: pr.Mode, Context: contextKey(p, lvl, role.Leader), ReadOnly: ro, Extra: pr.ExtraArgs,
			Prompt: full, NoPromptArgs: !pr.AutoSubmit})
	ex.PromptFile = file
	ex.Base = Baseline(dir) // before the agent can touch anything
	f.markSent(name, full)
	a, err := f.start(name, profile, p, dir, prompt, full, id, argv, claimed, ex)
	if err != nil {
		return nil, err
	}
	// Before autostart: the dialog reads as waiting, so an unanswered one
	// would swallow the first prompt (ADR-47).
	if !marked {
		f.answerTrust(f.T, time.Sleep, a.PaneID, p, pr)
	}
	f.autostart(f.T, time.Sleep, a.PaneID, p, pr, full, embedded)
	return a, nil
}

// firstPrompt builds the first prompt a launch sends: the worker playbook
// or leader orientation, the user's prompt, the graph brief and the task
// card. It records the playbook's fingerprint in ex.Config.
func (f *Fleet) firstPrompt(name, dir, prompt string, p tools.Profile, pr prefs.Spawn, lvl playbook.Level, role Role, card *board.Card, ex *startExtra) string {
	// The worker playbook goes in front of the first prompt only; the board
	// keeps the user's prompt as the goal (DESIGN §4, ADR-22). No prompt, no
	// playbook. A leader also gets its squad orientation, at every effort
	// level and whether or not the playbook is on (ADR-58).
	full := prompt
	pbText, pbSrc, trial, arm := "", []string(nil), "", ""
	lead := ""
	if role.Leader {
		lead = playbook.Leader()
	}
	// An interactive agent is told it reports progress, not done, until
	// the user ends the session (ADR-61), playbook on or off.
	if role.Interactive {
		lead = strings.TrimSpace(lead + "\n\n" + playbook.Interactive())
	}
	tb := f.seedTodo(name, prompt, card, pr.Playbook)
	switch {
	case pr.Playbook && prompt != "":
		var text string
		var src []string
		text, src, trial, arm = f.playbookFor(name, dir, p, lvl)
		if tl := ToolLayers(p, f.Profiles); tl != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + tl
		}
		if lead != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + lead
		}
		withTodo := text // its per-agent path stays out of the fingerprint (ADR-283)
		if tb != "" {
			withTodo = strings.TrimRight(text, "\n") + "\n\n" + tb
		}
		full = playbook.Compose(withTodo, prompt)
		pbText, pbSrc = text, src
		logx.For("fleet").Info("playbook", "agent", name, "effort", lvl, "sources", src, "bytes", len(full)-len(prompt))
	case lead != "" && prompt != "":
		full = playbook.Compose(lead, prompt)
		pbText = lead
	}
	ex.Config = f.fingerprint(lvl, dir, pbText, pbSrc, card)
	ex.Config.Arm = arm
	if trial != "" {
		ex.Config.Layers[playbook.TrialSource] = runs.Hash([]byte(trial))
	}
	if fam := layerFamily(p, f.Profiles); pr.Playbook && ex.Config.Layers != nil && playbook.Family(fam) != "" {
		ex.Config.Layers["family:"+fam] = runs.Hash([]byte(playbook.Family(fam)))
	}
	if p.Brief == tools.BriefLean { // no graph brief or earlier work either (ADR-352)
		lvl = playbook.Light
	}
	if gb := f.graphBrief(dir, prompt, lvl); gb != "" {
		full = strings.TrimRight(full, "\n") + "\n\n" + gb
	}
	if ew := f.earlierWork(dir, prompt, lvl); ew != "" {
		full = strings.TrimRight(full, "\n") + "\n\n" + ew
	}
	if body := strings.TrimRight(full, "\n"); body != "" {
		full = body + "\n\n" + startedLine(time.Now()) + full[len(body):]
	}
	// The task card goes last, so it is the final thing the agent reads
	// (ADR-43). A card with no prompt is still worth telling the agent.
	if cp := CardPrompt(card); cp != "" {
		if full != "" {
			full += "\n\n"
		}
		full += cp
	}
	return full
}

// playbookFor is the playbook text an agent of profile p gets before its
// tool layers, with its sources and its trial arm: the lean brief for a lean
// profile, which no trial varies (ADR-352), else the level's playbook with
// the user's, trial's and repo's layers.
func (f *Fleet) playbookFor(name, dir string, p tools.Profile, lvl playbook.Level) (text string, src []string, trial, arm string) {
	if p.Brief == tools.BriefLean {
		text, src = playbook.ResolveLean(f.Home, dir)
		return text, src, "", ""
	}
	trial, arm = f.trialArm(name, dir)
	text, src = playbook.ResolveTrial(lvl, f.Home, dir, trial)
	return text, src, trial, arm
}

// startedLine tells an agent when it started, so it can reason about
// wall-clock time against `date`.
func startedLine(t time.Time) string {
	return "Started: " + t.Format("Mon 2006-01-02 15:04 -07:00") + " (your start time; `date` gives the time now)."
}

// modeFor returns the starting mode to launch an agent with: the configured
// one when the profile knows it, "" otherwise. An unknown mode is logged and
// ignored rather than failing the launch, so a typo costs the mode, not the
// agent. Resume paths use it too, so a woken or adopted agent comes back in
// the same mode it started in (ADR-56).
func (f *Fleet) modeFor(name, profile string, p tools.Profile, mode string) string {
	if p.HasMode(mode) {
		return mode
	}
	logx.For("fleet").Warn("unknown mode for profile; ignoring",
		"agent", name, "profile", profile, "mode", mode)
	return ""
}

// startMode is the mode an agent starts in: the spawn's, else config.toml's,
// else the profile's default_mode.
func startMode(spawn, prefs string, p tools.Profile) string {
	switch {
	case spawn != "":
		return spawn
	case prefs != "":
		return prefs
	}
	return p.DefaultMode
}

// MaxLaunchCmd caps the shell command a spawn hands to tmux new-window with
// the prompt embedded. tmux rejects commands over about 16KB ("command too
// long"), and the playbook makes first prompts long.
const MaxLaunchCmd = 12000

// maxPromptArg is the longest prompt the launch shell may read from a file
// into one argument: Linux refuses an exec with an argument over 128 KiB.
const maxPromptArg = 120 << 10

// fenceDir is the dir a Claude agent's file tools may write in besides its
// own: the <repo>.wt/ dir its fleet worktree sits in, or "" for no fence
// (no worktree, or fence_writes = false) (ADR-79).
func fenceDir(w *board.Worktree, on bool) string {
	if w == nil || w.Path == "" || !on {
		return ""
	}
	return filepath.Dir(w.Path)
}

// launchVars prepares launching worker name with profile p and returns its
// Vars: the peer MCP server and hooks, with the user's global MCP servers
// switched off except those pr keeps (ADR-91), and the write fence for
// fence (ADR-79). When p loads the fleet plugin it writes the agent's
// plugin dir and points the Vars at it (ADR-99); if that fails the agent
// starts without it, on the hook settings and peer args as before. The
// subagents an earlier process of this name left are dropped: they died
// with it.
func (f *Fleet) launchVars(name, id string, p tools.Profile, pr prefs.Spawn, fence string, acp bool) tools.Vars {
	v := tools.AgentVars(f.Exe, name, id).UserMCP(p, pr.KeepMCP)
	status.DropHookSubs(f.Home, name)
	if p.UsesPlugin(acp) {
		dir := tools.PluginDir(f.Home, name)
		pl := tools.Plugin{Exe: f.Exe, Name: name, MCP: p.PluginMCP, NoStatus: acp, Pi: p.Family() == tools.FamilyPi}
		if err := tools.WritePlugin(dir, pl); err != nil {
			logx.For("fleet").Warn("plugin dir; starting without it", "agent", name, "dir", dir, "err", err)
		} else {
			v = v.WithPlugin(dir, p)
		}
	}
	fences := []string{fence, filepath.Dir(f.TodoPath(name))} // the agent edits its todo list (ADR-283)
	if acp {
		// The host writes the status; the settings only fence (ADR-99).
		v.Hooks = tools.ClaudeFence(fences...)
		return v
	}
	return v.Fenced(fences...)
}

// launchArgv builds the launch argv. When the embedded prompt would make the
// command too long for tmux, it writes the prompt to file, which the launch
// shell reads into the argument (tools.ShellCommandFile, ADR-251). Only when
// that fails, or the prompt is too big for one argument, does it rebuild
// without the prompt so it goes via the paste path.
func (f *Fleet) launchArgv(name string, p tools.Profile, v tools.Vars, l tools.Launch) (argv []string, file string, embedded bool) {
	argv, embedded = p.Argv(v, l)
	n := len(tools.ShellCommand(argv))
	if !embedded || n <= MaxLaunchCmd {
		return argv, "", embedded
	}
	log := logx.For("fleet")
	file = filepath.Join(f.Home, "prompts", name)
	err := os.MkdirAll(filepath.Dir(file), 0o700)
	if err == nil {
		err = os.WriteFile(file, []byte(l.Prompt), 0o600)
	}
	if err == nil && len(l.Prompt) <= maxPromptArg && len(tools.ShellCommandFile(argv, l.Prompt, file)) <= MaxLaunchCmd {
		return argv, file, true
	}
	log.Warn("prompt too long for the launch command; pasting it instead",
		"agent", name, "profile", p.Name, "bytes", n, "max", MaxLaunchCmd, "err", err)
	l.NoPromptArgs = true
	argv, embedded = p.Argv(v, l)
	return argv, "", embedded
}

// redactArgv replaces an embedded first prompt with a placeholder so the whole
// prompt does not end up in ~/.fleet/logs/fleet.log on every spawn.
func redactArgv(argv []string, prompt string) []string {
	if prompt == "" {
		return argv
	}
	out := make([]string, len(argv))
	for i, a := range argv {
		if strings.Contains(a, prompt) {
			out[i] = fmt.Sprintf("<prompt:%d bytes>", len(prompt))
			continue
		}
		out[i] = a
	}
	return out
}

// start runs argv in a new hidden agent window, tags the pane and writes the
// board entry. Shared by Spawn, Adopt and the queue drain. goal is the board
// goal; secret is the text redacted from the logged argv (the full first
// prompt). claimed: the board entry must still be "starting" once the pane
// exists, else the agent was closed mid-launch and the new pane is killed.
// ex carries the board fields worked out before the pane exists.
func (f *Fleet) start(name, profile string, p tools.Profile, dir, goal, secret, id string, argv []string, claimed bool, ex startExtra) (*board.Agent, error) {
	log := logx.For("fleet")
	if err := f.checkAccountScope(profile, dir); err != nil {
		return nil, err
	}
	if extra := f.Prefs.For(profile).Env; len(extra) > 0 {
		env := make(map[string]string, len(p.Env)+len(extra))
		maps.Copy(env, p.Env)
		maps.Copy(env, extra)
		p.Env = env
	}
	env := append(p.EnvList(), sysx.OwnerEnv+"="+OwnerTag(f.Home, name))
	if _, out, ok := graph.Find(f.Home, dir); ok {
		env = append(env, "GRAPHIFY_OUT="+out) // the repo's code graph (DESIGN §6.15)
	} else {
		env = append(env, "GRAPHIFY_OUT=") // unset parent's graph when this repo has none
	}
	// Browser opens go through the guard (ADR-200); acp hosts pass the PATH on to their tool.
	if err := browser.Install(f.Home, f.Exe); err != nil {
		log.Warn("browser guard not installed", "agent", name, "err", err)
	}
	env = browser.Env(env, f.Home)
	// Recursive deletes go through the rm guard beside it (ADR-334).
	if err := rmguard.Install(browser.Dir(f.Home), f.Exe, rmguard.Real(os.Getenv("PATH"), browser.Dir(f.Home))); err != nil {
		log.Warn("rm guard not installed", "agent", name, "err", err)
	}
	env = append(env, rmguard.DirEnv+"="+dir)
	argv, err := spawnWrap(name, dir, argv)
	if err != nil {
		return nil, err
	}
	argv = tools.KeyringWait(p, f.Exe, argv)
	cmd := tools.ShellCommand(argv)
	if ex.PromptFile != "" {
		cmd = tools.ShellCommandFile(argv, secret, ex.PromptFile)
	}
	pane, err := f.T.SpawnKeep(Session, WindowPrefix+name, dir, env, cmd)
	if err != nil {
		log.Error("spawn failed", "agent", name, "err", err)
		return nil, err
	}
	f.T.SetPaneOption(pane, "@fleet_agent", name)
	f.T.SetPaneOption(pane, "@role", "agent")
	f.T.Run("set-option", "-s", "-t", Session, "escape-time", "10")
	f.T.Run("set-option", "-g", "mouse", "on")
	if afterTag != nil {
		afterTag(f, pane)
	}
	now := time.Now()
	a := &board.Agent{Name: name, Profile: profile, Patterns: p.Patterns, Dir: dir, Goal: goal, SessionID: id,
		PaneID: pane, Status: string(status.Unknown), Created: now, StatusSince: now, LastChange: now,
		Baseline: ex.Base, Worktree: ex.Worktree, NoWorktree: ex.NoWorktree, Card: ex.Card, Effort: ex.Effort, Model: ex.Model, Mode: ex.Mode,
		Leader: ex.Role.Leader, LeadBy: ex.Role.LeadBy, Interactive: ex.Role.Interactive, Errand: ex.Role.Errand, Driver: ex.Driver,
		FleetVersion: Version, Config: ex.Config, RecycleTold: ex.RecycleTold}
	if a.ACP() {
		a.ACPServer, a.Where = p.ACPLabel(), p.Where()
	}
	if a.Where != "" {
		f.T.SetPaneOption(pane, "@fleet_where", board.WhereBadge(a.Where)) // the badge on its pane border (ADR-150)
	}
	if goal != "" && secret != "" {
		a.PromptAt = now // a spawn with a task: the turn it starts should end in a report (ADR-68)
	}
	a.SetOwner(ex.Role.Admiral)
	if err := f.Store.Update(func(b *board.Board) error {
		old, ok := b.Agents[name]
		if claimed {
			// A Refresh between the pane tag and this write may already have
			// adopted this pane and reclassified it; that is still our claim.
			if !ok || (old.Status != string(status.Starting) && old.PaneID != pane) {
				return errNotStarting
			}
			a.Created = old.Created // a queued agent keeps its place in time
		} else if ok && ex.Resume && old.PaneID != pane {
			// Resume checked the name before its ready wait, not under the lock.
			return fmt.Errorf("agent %q already exists", name)
		}
		b.Agents[name] = a
		b.DropClosed(name) // a new agent of the name is not the closed one
		return nil
	}); err != nil {
		if kerr := f.KillPane(pane); kerr != nil {
			log.Warn("pane of a failed spawn not killed", "agent", name, "pane", pane, "err", kerr)
		}
		log.Error("board write failed", "agent", name, "err", err)
		return nil, err
	}
	log.Info("started", "agent", name, "profile", profile, "dir", dir, "pane", pane, "session_id", id, "argv", redactArgv(argv, secret))
	return a, nil
}

// startExtra are the board fields spawn and adopt work out before the pane
// exists.
type startExtra struct {
	Base       *board.GitBase
	Worktree   *board.Worktree
	NoWorktree bool
	Card       *board.Card
	Role       Role
	Effort     string
	Model      string // board.Agent.Model
	Mode       string // board.Agent.Mode
	Driver     string // board.Agent.Driver
	Resume     bool   // a resume: the name must still be free (ADR-95)
	PromptFile string // the shell reads the embedded prompt (secret) from here (ADR-251)
	Config     *board.RunConfig
	// RecycleTold is a resumed agent's recycle mark: its session was hinted
	// already and must not be again (ADR-285).
	RecycleTold time.Time
}

// layerFamily is the tool family whose built-in layer p's agents get: p's
// own when it has one, else that of the profile p takes its ACP server from
// (kagent-homelab gets kagent's), ADR-194.
func layerFamily(p tools.Profile, ps map[string]tools.Profile) string {
	if b, ok := ps[p.ACPFrom]; ok && playbook.Family(p.Family()) == "" {
		return b.Family()
	}
	return p.Family()
}

// ToolLayers is what profile p (one of ps) adds after the worker playbook,
// for its agents only: its tool family's built-in layer (ADR-194), then its
// prompt_note with the tool's quirks (ADR-156).
func ToolLayers(p tools.Profile, ps map[string]tools.Profile) string {
	return strings.TrimSpace(playbook.Family(layerFamily(p, ps)) + "\n\n" + strings.TrimSpace(p.PromptNote))
}

// Version is the running fleet build ("v1.2.0", else a revision), set by
// main; start records it on the board (ADR-77). "" in tests.
var Version string

// afterTag, when set by a test, runs between tagging a new pane and the
// board write in start.
var afterTag func(f *Fleet, pane string)

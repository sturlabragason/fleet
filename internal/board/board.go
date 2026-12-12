// Package board stores agent state in ~/.fleet/board.json (flock + atomic rename)
// and appends status transitions to events.jsonl.
package board

import (
	"sort"
	"strconv"
	"time"

	"github.com/sturlabragason/fleet/internal/jsonx"
	"github.com/sturlabragason/fleet/internal/status"
)

// Agent is one board entry.
type Agent struct {
	Name        string    `json:"name"`
	Profile     string    `json:"profile"`
	Patterns    string    `json:"patterns"`
	Dir         string    `json:"dir"`
	Goal        string    `json:"goal,omitempty"`
	SessionID   string    `json:"session_id,omitempty"`
	PaneID      string    `json:"pane_id"`
	Status      string    `json:"status"`
	StatusSince time.Time `json:"status_since"`
	LastLine    string    `json:"last_line"`
	Hash        uint64    `json:"hash"`
	LastChange  time.Time `json:"last_change"`
	Created     time.Time `json:"created"`
	// Plan is an ACP agent's plan progress, "3/7", from its state file
	// while it has an unfinished plan (ADR-229).
	Plan string `json:"plan,omitempty"`
	// Subagents come from the tool's session event log (DESIGN.md §4
	// Subagents); SubLogOffset is how far that log has been read.
	Subagents    []status.Subagent `json:"subagents,omitempty"`
	SubLogOffset int64             `json:"sub_log_offset,omitempty"`
	// SubKnown maps recent subagent agentIds to their launch, so a
	// write_agent can re-wake one already pruned from Subagents.
	SubKnown []status.KnownSub `json:"sub_known,omitempty"`
	// Report is the agent's latest report to the admiral (DESIGN §6.7).
	Report *Report `json:"report,omitempty"`
	// Stuck is the current stuck episode and the error-repeat memory the
	// stuck rule keeps between refreshes (DESIGN §4, ADR-45).
	Stuck *status.StuckState `json:"stuck,omitempty"`
	// Baseline is the dir's git state at spawn, so auto-close can tell the
	// agent's own changes from earlier ones (DESIGN §6.7). nil: not a git
	// work tree, adopted, or spawned by an older fleet.
	Baseline *GitBase `json:"baseline,omitempty"`
	// Exit is the first sighting of the agent's dead pane (DESIGN §6.7,
	// ADR-33); set once, so each death is reported once.
	Exit *Exit `json:"exit,omitempty"`
	// Closing is when a close of an acp agent began: its host exits cleanly
	// on the stop request before fleet kills the window, and the dead-pane
	// reaper must not report that as a death (ADR-74).
	Closing time.Time `json:"closing,omitzero"`
	// Worktree is the git worktree the agent works in: the one spawn made
	// for it, or the linked worktree an adopted session was already in
	// (DESIGN §4, ADR-39). nil: it works in a plain checkout. Dir is the
	// same path; this records the branch and where it came from, so close
	// and sweep can name the work left behind.
	Worktree *Worktree `json:"worktree,omitempty"`
	// NoWorktree keeps a queued agent's opt-out, so the drain starts it the
	// way the spawn asked (DESIGN §4).
	NoWorktree bool `json:"no_worktree,omitempty"`
	// Errand: the spawn named effort light with no worktree, so the agent
	// queues and counts in the max_errands lane (ADR-263). A spawn that
	// only defaulted to light is not one.
	Errand bool `json:"errand,omitempty"`
	// QueueRank is a queued agent's place after a queue move (ADR-269):
	// lower starts first. 0 sorts it by Created, after every moved agent.
	QueueRank int64 `json:"queue_rank,omitempty"`
	// Card is the task card the spawn attached (DESIGN §18 #5/#6, ADR-43).
	// nil: the spawn had no card and the agent behaves as it always did.
	Card *Card `json:"card,omitempty"`
	// Leader marks an agent that runs a squad of its own: it gets the squad
	// peer tools and its members' reports (DESIGN §6.11, ADR-53).
	Leader bool `json:"leader,omitempty"`
	// LeadBy is the leader this agent reports to. "" is the admiral, which
	// is where every agent reported before ADR-53.
	LeadBy string `json:"lead_by,omitempty"`
	// Admiral is the admiral that owns the agent (DESIGN §6.12, ADR-64).
	// "" is main, which is what every agent had before several admirals.
	Admiral string `json:"admiral,omitempty"`
	// Effort is the worker playbook level: light, standard or pro (DESIGN
	// §4, ADR-57). A queued agent keeps what the spawn asked for, "" being
	// the default; once started it holds the level actually used, which
	// wake reuses for the context args (ADR-60). "" on a started agent
	// means adopted, or started by an older fleet.
	Effort string `json:"effort,omitempty"`
	// DoneBounces counts the done reports fleet sent back because the
	// agent's own work was left behind (ADR-160).
	DoneBounces int `json:"done_bounces,omitempty"`
	// MapNudged is set when fleet sent a done back because the agent did
	// not read the code map (ADR-282); once per task, apart from DoneBounces.
	MapNudged bool `json:"map_nudged,omitempty"`
	// TweaksShown are the queued tweaks (item UUIDs) fleet's last refusal
	// of a done listed: the refusal gives each one's text, so they have
	// reached the agent (ADR-164).
	TweaksShown []string `json:"tweaks_shown,omitempty"`
	// Model is the model the agent runs (ADR-100). A queued agent keeps the
	// model its spawn named, "" being none; once started it holds the model
	// fleet launched it with, which wake reuses. "" on a started agent
	// means the profile's own model.
	Model string `json:"model,omitempty"`
	// Mode is the starting mode the spawn named ("autopilot"), which wake
	// reuses; "" = config.toml's, else the profile's default_mode.
	Mode string `json:"mode,omitempty"`
	// Interactive marks an agent the user talks to directly: it is never
	// auto-closed, and fleet_send refuses to type while the user has its
	// pane open (ADR-61).
	Interactive bool `json:"interactive,omitempty"`
	// UserAt is the user's last key press seen in the agent's pane (tmux
	// client_activity while the pane was the client's active one). For
	// UserHold after it the agent counts as the user's (ADR-61).
	UserAt time.Time `json:"user_at"`
	// Milestones is how many top-level items of its todo list were ticked
	// when a turn of the user's last ended, so a newly ticked one makes one
	// "For you" card (ADR-324 amendment).
	Milestones int `json:"milestones,omitempty"`
	// PromptAt is when fleet last handed the agent work: its spawn task or a
	// text fleet_send. A turn that ends after it with no final report is
	// "no report" (ADR-68).
	PromptAt time.Time `json:"prompt_at"`
	// NoReportTold is when the owner was told this agent stopped without a
	// report; once per task, so a newer PromptAt re-arms it (ADR-68).
	NoReportTold time.Time `json:"no_report_told"`
	// OpenNudges counts the times fleet sent the agent the open items of
	// its todo list instead of telling the owner it stopped without a
	// report, for the task that began at OpenNudgeTask (ADR-300).
	OpenNudges    int       `json:"open_nudges,omitempty"`
	OpenNudgeTask time.Time `json:"open_nudge_task,omitzero"`
	// LimitUntil is when the usage limit its tool hit resets: while it is
	// ahead the agent shows "limited" and its account takes no new spawns
	// (ADR-218). LimitResumed is the reset of its last episode, ended by a continue or by work.
	LimitUntil   time.Time `json:"limit_until,omitzero"`
	LimitResumed time.Time `json:"limit_resumed,omitzero"`
	// SessionLimit is when its tool's own session limit stopped it (Copilot's
	// "Session limit reached"): no reset comes, so it shows "limited", fleet
	// refuses prompts to it and files a blocked report once, at
	// SessionLimitTold (ADR-314). Work without the notice clears both.
	SessionLimit     time.Time `json:"session_limit,omitzero"`
	SessionLimitTold time.Time `json:"session_limit_told,omitzero"`
	// RecycleTold is when the owner was told to hand this agent's work to a
	// fresh agent; once per agent (ADR-71).
	RecycleTold time.Time `json:"recycle_told"`
	// ResurfacedAt is the At of the open ask whose long wait the owner was
	// last told about; once per report, so a newer report re-arms it (ADR-130).
	ResurfacedAt time.Time `json:"resurfaced_at"`
	// AskHandled is when the admiral closed the agent's open question or
	// blocked report without a send (`fleet_note done=<agent>`): it acted on
	// the ask itself, so it no longer waits on the user (ADR-90 (f)).
	AskHandled time.Time `json:"ask_handled,omitzero"`
	// TurnAt is when the agent's latest turn began: the refresher's last
	// switch to working after an idle of at least NoReportAfter (a shorter
	// idle is a boundary inside one turn). It is what the user's agents are
	// judged by, since what the user types sets no PromptAt (ADR-68).
	TurnAt time.Time `json:"turn_at"`
	// Progress is the agent's own latest "progress: NN% eta HH:MM" line
	// (ADR-237); BarAt draws nothing when it is older than the task.
	Progress *Progress `json:"progress,omitempty"`
	// ProgressLog is every progress line it reported, oldest first; the run
	// ledger keeps it so the agents' own ETAs can be scored (ADR-243).
	ProgressLog []Progress `json:"progress_log,omitempty"`
	// TaskAt is when its current task began: the first prompt after a done
	// report; zero means the task it was created with (ADR-237). PromptAt
	// moves on every send, so it can't tell a new task from a nudge.
	TaskAt time.Time `json:"task_at,omitzero"`
	// Driver is "acp" for an agent run under `fleet acp-host` (DESIGN §7d,
	// ADR-74); "" is the tmux driver, which every agent had before it.
	Driver string `json:"driver,omitempty"`
	// ACPServer names the ACP server an acp agent's host was started with
	// (tools.Profile.ACPLabel, ADR-77): "copilot --acp", "agy acp",
	// "claude-agent-acp@0.103.0". "" on a tmux agent or one started before
	// v1.2.0.
	ACPServer string `json:"acp_server,omitempty"`
	// Where is where the agent runs (ADR-150): "" on this machine, else
	// "<kind>:<target>" from its profile's driver, as "cluster:admin@homelab"
	// for a kagent agent (tools.Profile.Where).
	Where string `json:"where,omitempty"`
	// FleetVersion is the fleet build that last started the agent's window
	// (spawn, wake or adopt; ADR-77). "" before v1.2.0.
	FleetVersion string `json:"fleet_version,omitempty"`
	// Config fingerprints what shaped the run: playbook layers, the repo's
	// agent notes, the route (ADR-170). nil before v1.x or for an adopted
	// session.
	Config *RunConfig `json:"config,omitempty"`
	// Boot is the kernel boot id under which fleet last saw the agent's
	// pane alive; a paneless agent from an earlier boot is lost, not gone
	// (ADR-297). LostTold: its owner was told it was lost. LostFrom: its
	// status when the machine stopped, which decides whether fleet resumes
	// it by itself; cleared once that resume was tried.
	Boot     string `json:"boot,omitempty"`
	LostTold bool   `json:"lost_told,omitempty"`
	LostFrom string `json:"lost_from,omitempty"`

	// extra holds board keys this build does not know, so they survive a
	// round trip (ADR-58).
	extra jsonx.Extra
}

// Card is a spawn's task card: what the task is, how fleet checks it is
// done, and where the agent writes its result (DESIGN §18 #5/#6, ADR-43).
// Every field is optional; a card with none of them is no card at all.
type Card struct {
	// Goal is the one-line task statement shown on the tile and in
	// fleet_info. Agent.Goal keeps the full first prompt.
	Goal string `json:"goal,omitempty"`
	// Check is the done-check: a shell command fleet runs in the agent's
	// dir when the agent reports done. "" means fleet cannot verify done.
	Check string `json:"check,omitempty"`
	// Want is the exit code Check must return to pass (normally 0).
	Want int `json:"want,omitempty"`
	// Result is the file the agent is told to write, relative to its dir.
	Result string `json:"result,omitempty"`
	// May lists standing permissions the user gave for this task, such as
	// merge-local, push-main or deploy (free text, fleet#32).
	May []string `json:"may,omitempty"`
	// Route is the saved route that filled this spawn's arguments, "" for
	// none (ADR-170).
	Route string `json:"route,omitempty"`
	// Stage is the plan stage the agent runs, write or review, "" outside
	// a plan (ADR-203).
	Stage string `json:"stage,omitempty"`
	// BurnUntil is when a burn agent's window ends (its account's weekly
	// reset, ADR-190): fleet refuses to spawn or start it after this and
	// closes it once this passes. A burn agent without one is refused.
	BurnUntil time.Time `json:"burn_until,omitzero"`
	// Args are extra launch args the spawner asked for (fleet burn: the
	// tool's maximum reasoning effort).
	Args []string `json:"args,omitempty"`
	// Checked is the last done-check run; nil until one has finished.
	Checked *Check `json:"checked,omitempty"`
	// Started is when a done-check run was claimed. It is the claim marker
	// that keeps one check to one run (ADR-43): a second done report, or a
	// sweep, sees it and stands down. A claim older than the timeout is
	// stale — its runner died — and may be taken again.
	Started time.Time `json:"started"`
	extra   jsonx.Extra
}

// Check is one done-check run.
type Check struct {
	At   time.Time `json:"at"`
	Cmd  string    `json:"cmd"`
	Want int       `json:"want"`
	// Code is the exit status, or -1 when the command never finished.
	Code int  `json:"code"`
	Pass bool `json:"pass"`
	// Err says why the command could not run or did not finish ("" = it did).
	Err string `json:"err,omitempty"`
	// Out is the tail of the combined output.
	Out   string `json:"out,omitempty"`
	extra jsonx.Extra
}

// Verdict is the one-line pass/fail an admiral, a tile or fleet info shows.
func (c *Check) Verdict() string {
	switch {
	case c == nil:
		return ""
	case c.Pass:
		return "pass (exit " + strconv.Itoa(c.Code) + ")"
	case c.Err != "":
		return "fail (" + c.Err + ")"
	}
	return "fail (exit " + strconv.Itoa(c.Code) + ", want " + strconv.Itoa(c.Want) + ")"
}

// Worktree is an agent's own git worktree and branch.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Repo   string `json:"repo,omitempty"` // main worktree it was made from
	extra  jsonx.Extra
}

// Exit is how an agent's process ended, as tmux reported it.
type Exit struct {
	// Code is the exit status; nil when killed by a signal or tmux did not say.
	Code *int `json:"code,omitempty"`
	// Signal is the signal number that ended it, 0 for none.
	Signal int       `json:"signal,omitempty"`
	At     time.Time `json:"at"`
	extra  jsonx.Extra
}

// Clean reports an exit with status 0 and no signal.
func (e *Exit) Clean() bool { return e != nil && e.Code != nil && *e.Code == 0 && e.Signal == 0 }

// GitBase is a work tree's state before an agent started.
type GitBase struct {
	Head      string            `json:"head"`
	Dirty     map[string]string `json:"dirty,omitempty"` // path -> "XY fingerprint"
	Worktrees []string          `json:"worktrees,omitempty"`
	extra     jsonx.Extra
}

// Report is one agent report: done, blocked, question or progress.
type Report struct {
	State   string    `json:"state"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
	extra   jsonx.Extra
}

// Schema is the shape version of fleet's JSON outputs: board.json, `fleet ls
// --json` and the `fleet web` event stream (ADR-126). An added key keeps it; a
// renamed or removed key bumps it, and a consumer refuses a number it does not
// know. It is the one constant for all three.
const Schema = 1

// Board is the whole file.
type Board struct {
	// Schema is the Schema of the build that last wrote the file. 0 is a
	// board.json from before the key existed, whose shape is schema 1. An
	// older build writes its own, lower number over a newer one's: the keys
	// it maintains have its shape, so a newer reader can tell and migrate.
	Schema int               `json:"schema"`
	Agents map[string]*Agent `json:"agents"`
	// Handoffs are the pushed branches fleet merges on green CI, by agent
	// name (ADR-267). Board-level, so a handoff outlives its agent's close.
	Handoffs map[string]*Handoff `json:"handoffs,omitempty"`
	// LegacyClosed is the "closed" key of a board.json written before
	// ADR-113, or by an older build still running. The records now live in
	// closed.json (see closed.go); the next Update moves these there. Use
	// the Closed methods, never this field.
	LegacyClosed map[string]*Closed `json:"closed,omitempty"`
	extra        jsonx.Extra

	store     *Store
	closed    map[string]*Closed // nil until read
	closedOld []byte
	closedErr error
}

// Sorted returns agents sorted by name.
func (b *Board) Sorted() []*Agent {
	var out []*Agent
	for _, a := range b.Agents {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

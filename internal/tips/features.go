package tips

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Feature is one user-facing feature in the registry (ADR-335): what the
// user says to get it, the tool call behind it, when to suggest it and
// whether it is on by default. The admiral's brief and `fleet tips
// features` read it; the date it shipped comes from CHANGELOG.md.
type Feature struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	ADRs []int  `json:"adrs"`
	// Say is what the user can say to the admiral to get it.
	Say string `json:"say"`
	// Tool is the admiral tool call or CLI command behind it.
	Tool string `json:"tool"`
	// When is the condition under which the admiral suggests it.
	When string `json:"when"`
	// Default is "on" (works without setup) or "opt-in" (the user turns it on).
	Default string `json:"default"`
	// Uses are the tool-use ledger names (fleet_wall.deck, cli.canvas) and
	// tip feature keys whose use means the feature is in use.
	Uses []string `json:"uses"`
	// Tip is the tip catalogue id that carries it to the status line, if any.
	Tip string `json:"tip,omitempty"`
}

// RegistryFrom is the first ADR the registry check holds to: every ADR from
// here on that CHANGELOG.md names is a feature's or listed in NotFeatures.
// Older ADRs were covered by hand when the registry was written.
const RegistryFrom = 335

// NotFeatures are ADRs from RegistryFrom on that CHANGELOG.md names but
// that add no feature the user would be told about (a fix, an internal
// change); each needs a reason in a comment.
var NotFeatures = []int{
	337, // desktop notifications show the fleet icon; it installs itself, nothing to suggest
	339, // stale admiral asks expire on the user's own messages; automatic, nothing to suggest
	341, // [spawn] wrap is a config-only sandbox hook the user sets once; nothing fleet sees to suggest it from
	340, // [spawn] preflight is a config-only gate the user sets once; nothing fleet sees to suggest it from
	343, // a slipped click no longer copies; a fix, nothing to suggest
	347, // copilot panes wait for an unlocked keyring; automatic, nothing to suggest
	350, // mid-turn mail through the PostToolUse hook; automatic, nothing to suggest
	351, // a no-merge-right done is filed as awaiting merge, not blocked; automatic, nothing to suggest
	357, // a prompt answer is bound to the command it approves; automatic, nothing to suggest
}

// Features is the registry: every user-facing feature, roughly in the
// order a new user meets them.
var Features = []Feature{
	{ID: "deck", Name: "decision deck", ADRs: []int{245, 305}, Say: "go through the open questions with me one by one", Tool: "fleet_wall action=deck", When: "two or more agents wait on the user", Default: "on", Uses: []string{"fleet_wall.deck", "cli.deck", "deck"}, Tip: "deck"},
	{ID: "panels", Name: "panels side pane with the For-you feed and live todos", ADRs: []int{281, 289, 295, 324, 345, 355, 356}, Say: "open the panels beside you", Tool: "fleet_wall action=sidepane_open name=panels", When: "the panels side pane is not open", Default: "on", Uses: []string{"panels"}, Tip: "panels"},
	{ID: "day", Name: "what waits on you", ADRs: []int{130, 266}, Say: "what's waiting on me?", Tool: "fleet_recall / fleet day", When: "an ask is older than two hours", Default: "on", Uses: []string{"cli.day", "day"}, Tip: "day"},
	{ID: "phone", Name: "phone page", ADRs: []int{253}, Say: "how do I answer from my phone?", Tool: "fleet web, then /phone", When: "the user is away from the desk", Default: "opt-in", Uses: []string{"/phone"}, Tip: "phone"},
	{ID: "away", Name: "away recap", ADRs: []int{246, 270}, Say: "what happened while I was away?", Tool: "fleet away", When: "the user comes back after an hour or more", Default: "on", Uses: []string{"cli.away", "away"}, Tip: "away"},
	{ID: "rollback", Name: "turn checkpoints and rollback", ADRs: []int{252, 259}, Say: "roll <agent> back to before its last turn", Tool: "fleet_repo rollback / fleet rollback", When: "an agent's last turn broke something", Default: "on", Uses: []string{"fleet_repo.rollback", "fleet_repo.checkpoints", "cli.rollback", "cli.checkpoints", "rollback", "checkpoints"}, Tip: "rollback"},
	{ID: "takeover", Name: "take over an agent", ADRs: []int{82}, Say: "let me take over <agent>", Tool: "fleet_takeover", When: "the user wants to steer an agent by hand", Default: "on", Uses: []string{"fleet_takeover", "cli.takeover", "takeover"}, Tip: "takeover"},
	{ID: "hideall", Name: "clear and restore the wall", ADRs: []int{88, 244}, Say: "clear the wall", Tool: "fleet_wall action=hide_all / restore", When: "eight or more agents crowd the wall", Default: "on", Uses: []string{"fleet_wall.hide_all"}, Tip: "hideall"},
	{ID: "sidepane", Name: "side panes (board, tasks, timew, usage)", ADRs: []int{261, 330}, Say: "open the board beside you", Tool: "fleet_wall action=sidepane_open name=<view>", When: "the user asks how agents or limits stand", Default: "opt-in", Uses: []string{"fleet_wall.sidepane_open", "cli.sidepane", "sidepane"}, Tip: "sidepane"},
	{ID: "changes", Name: "what's new", ADRs: []int{30}, Say: "what's new in fleet?", Tool: "fleet_changes / Alt-g", When: "after an upgrade", Default: "on", Uses: []string{"cli.changes", "changes"}, Tip: "changes"},
	{ID: "squad", Name: "squads with a lead", ADRs: []int{158}, Say: "run this as a squad", Tool: "fleet_spawn leader=true", When: "a job splits into three or more parts", Default: "on", Uses: []string{"squad", "fleet_spawn+leader"}, Tip: "squad"},
	{ID: "park", Name: "park and wake", ADRs: []int{44, 297}, Say: "park the idle agents", Tool: "fleet_park / fleet wake", When: "memory is low or many agents sit idle", Default: "on", Uses: []string{"fleet_park.park", "fleet_park.wake", "cli.park", "cli.wake", "park"}, Tip: "park"},
	{ID: "present", Name: "presenting mode", ADRs: []int{200}, Say: "I'm presenting", Tool: "fleet_wall action=present_on", When: "the user shares the screen", Default: "on", Uses: []string{"fleet_wall.present_on", "cli.present", "present"}, Tip: "present"},
	{ID: "recall", Name: "recall past work", ADRs: []int{119, 282}, Say: "where was I on <topic>?", Tool: "fleet_recall / fleet recall", When: "the user or an agent restarts a topic", Default: "on", Uses: []string{"fleet_recall", "cli.recall", "recall"}, Tip: "recall"},
	{ID: "trix", Name: "proven tricks", ADRs: []int{240, 262}, Say: "what tricks are proven for <task>?", Tool: "fleet_query tricks / fleet trix", When: "before a spawn on a kind of task done before", Default: "on", Uses: []string{"fleet_query+select", "cli.trix", "trix"}, Tip: "trix"},
	{ID: "canvas", Name: "live canvas", ADRs: []int{332}, Say: "show it on the canvas", Tool: "fleet canvas put FILE / fleet canvas open", When: "an agent makes a visual the user should see now", Default: "on", Uses: []string{"cli.canvas"}},
	{ID: "pomodoro", Name: "pomodoro timer", ADRs: []int{286, 336}, Say: "start a pomodoro", Tool: "fleet_wall action=pomodoro arg=start", When: "the user starts a focus block", Default: "opt-in", Uses: []string{"fleet_wall.pomodoro", "cli.pomodoro"}},
	{ID: "timer", Name: "timewarrior timer", ADRs: []int{301}, Say: "start my timer on <tag>", Tool: "fleet_wall action=timer arg=\"start <tag>\"", When: "the user switches to tracked work", Default: "opt-in", Uses: []string{"fleet_wall.timer", "cli.timer"}},
	{ID: "threads", Name: "threads", ADRs: []int{270}, Say: "keep a thread on <topic>", Tool: "fleet_thread / fleet threads", When: "a topic runs over several agents or days", Default: "on", Uses: []string{"fleet_thread.list", "fleet_thread.show", "cli.threads"}},
	{ID: "autostart", Name: "fleet back after a reboot", ADRs: []int{297, 319}, Say: "bring fleet back after a reboot", Tool: "fleet autostart install", When: "the machine rebooted and agents were lost", Default: "opt-in", Uses: []string{"cli.autostart"}},
	{ID: "rounds", Name: "decision rounds", ADRs: []int{291}, Say: "batch my decisions at 9 and 15", Tool: "fleet rounds install, [rounds] times", When: "asks interrupt the user many times a day", Default: "opt-in", Uses: []string{"cli.rounds"}},
	{ID: "schedule", Name: "scheduled routes", ADRs: []int{210, 211}, Say: "run <route> every Monday at 8", Tool: "fleet schedule add <route> \"<calendar>\"", When: "the user asks for the same job again and again", Default: "opt-in", Uses: []string{"cli.schedule"}},
	{ID: "plan", Name: "plans with dependencies and review", ADRs: []int{203, 346}, Say: "run these tasks as a plan, B after A", Tool: "fleet run plan.toml", When: "tasks depend on each other", Default: "on", Uses: []string{"cli.run"}},
	{ID: "queue", Name: "spawn queue order", ADRs: []int{23, 269}, Say: "start <agent> next", Tool: "fleet queue <name> top", When: "agents wait in the queue", Default: "on", Uses: []string{"cli.queue"}},
	{ID: "interactive", Name: "interactive agents", ADRs: []int{61}, Say: "let me talk to the agent myself", Tool: "fleet_spawn interactive=true", When: "the user wants a back-and-forth with one agent", Default: "on", Uses: []string{"fleet_spawn+interactive"}},
	{ID: "adopt", Name: "adopt a session", ADRs: []int{74, 184}, Say: "bring my session about <words> into fleet", Tool: "fleet adopt <words>", When: "the user worked in a tool outside fleet", Default: "on", Uses: []string{"cli.adopt", "fleet_adopt"}},
	{ID: "merge", Name: "merge and CI handoff", ADRs: []int{48, 206, 267}, Say: "merge the green branches", Tool: "fleet merge --queue", When: "several branches wait for main", Default: "on", Uses: []string{"cli.merge"}},
	{ID: "touching", Name: "overlap check", ADRs: []int{136, 223}, Say: "does anyone else touch these files?", Tool: "fleet touching <files>", When: "two agents work in one repo", Default: "on", Uses: []string{"cli.touching"}},
	{ID: "graph", Name: "code map", ADRs: []int{128, 207, 282}, Say: "what does <file> touch?", Tool: "fleet graph find|show", When: "before a change in an unfamiliar part", Default: "on", Uses: []string{"cli.graph"}},
	{ID: "exec", Name: "builds on another machine", ADRs: []int{107}, Say: "run heavy builds on the build host", Tool: "fleet exec -- <cmd>, [exec] host", When: "builds slow the laptop", Default: "opt-in", Uses: []string{"cli.exec"}},
	{ID: "burn", Name: "quota burn before reset", ADRs: []int{190, 235}, Say: "use the quota left before it resets", Tool: "fleet burn --live", When: "a subscription resets soon with quota left", Default: "opt-in", Uses: []string{"cli.burn"}},
	{ID: "usage", Name: "account limits", ADRs: []int{218, 330, 353, 354}, Say: "how much quota is left?", Tool: "fleet_wall action=sidepane_open name=usage", When: "a usage limit stops an agent", Default: "on", Uses: []string{"cli.usage"}},
	{ID: "spend", Name: "spend per agent", ADRs: []int{97, 179, 326}, Say: "what has today cost?", Tool: "fleet spend --today", When: "the user asks about cost", Default: "on", Uses: []string{"cli.spend"}},
	{ID: "stats", Name: "run scorecards", ADRs: []int{170, 260, 279}, Say: "how are the agents doing this week?", Tool: "fleet stats --runs / fleet perf", When: "a weekly review", Default: "on", Uses: []string{"cli.stats", "cli.perf"}},
	{ID: "estimate", Name: "time estimates", ADRs: []int{208}, Say: "how long will this take?", Tool: "fleet estimate", When: "the user asks when work will be done", Default: "on", Uses: []string{"cli.estimate"}},
	{ID: "retro", Name: "playbook trials", ADRs: []int{204}, Say: "test this playbook change on half the spawns", Tool: "fleet retro trial", When: "a rule change needs evidence", Default: "opt-in", Uses: []string{"cli.retro"}},
	{ID: "rules", Name: "standing rules", ADRs: []int{131, 239, 325}, Say: "from now on, always <rule>", Tool: "fleet_rule / fleet rule add", When: "the user corrects the same thing twice", Default: "on", Uses: []string{"fleet_note+rule", "cli.rule"}},
	{ID: "notes", Name: "notes and pins", ADRs: []int{164, 304, 331}, Say: "remember that <fact>", Tool: "fleet_note", When: "the user states a decision or fact", Default: "on", Uses: []string{"fleet_note", "cli.note"}},
	{ID: "pages", Name: "decision pages", ADRs: []int{197, 199, 245, 268}, Say: "put the choices on a page", Tool: "fleet page publish / fleet_page", When: "a decision has more than two options", Default: "on", Uses: []string{"cli.page"}},
	{ID: "deliver", Name: "deliver a file", ADRs: []int{294}, Say: "copy that draft for me", Tool: "fleet deliver <file>", When: "an agent made a draft the user sends", Default: "on", Uses: []string{"cli.deliver"}},
	{ID: "copy", Name: "copy the last command", ADRs: []int{329}, Say: "copy the command <agent> gave me", Tool: "Alt-y / fleet copy", When: "an agent hands the user a command", Default: "on", Uses: []string{"cli.copy"}},
	{ID: "monitors", Name: "two monitors", ADRs: []int{108, 316}, Say: "put the wall on my second screen", Tool: "fleet up --monitors 2", When: "the user has a second screen", Default: "opt-in", Uses: []string{"cli.up+monitors"}},
	{ID: "theme", Name: "themes", ADRs: []int{166, 174, 175}, Say: "change the theme", Tool: "T in the overview / fleet theme", When: "the user dislikes the colours", Default: "on", Uses: []string{"cli.theme"}},
	{ID: "ghost", Name: "ghost look", ADRs: []int{342}, Say: "turn the ghost UI on (or off)", Tool: "fleet ui ghost / fleet ui classic", When: "the user wants the operator-console look, or the plain wall back", Default: "opt-in", Uses: []string{"cli.ui"}},
	{ID: "web", Name: "web board", ADRs: []int{66, 253}, Say: "show the board in my browser", Tool: "fleet web", When: "the user is away from the terminal", Default: "opt-in", Uses: []string{"cli.web"}},
	{ID: "handoff", Name: "handoff to a fresh session", ADRs: []int{256, 290, 327}, Say: "start a fresh admiral session", Tool: "fleet_handoff", When: "the admiral's context is nearly full", Default: "on", Uses: []string{"fleet_admiral.handoff"}},
	{ID: "lease", Name: "file leases", ADRs: []int{348}, Say: "reserve <file> for this worktree for an hour", Tool: "fleet lease <file> --ttl 1h", When: "two worktrees may edit the same file", Default: "opt-in", Uses: []string{"cli.lease"}},
	{ID: "todo", Name: "todo lists", ADRs: []int{283, 300, 338}, Say: "what's on <agent>'s list?", Tool: "fleet_info <agent>", When: "the user asks what an agent has left", Default: "on", Uses: []string{"fleet_info"}},
	{ID: "harness", Name: "agent CLI updates", ADRs: []int{236}, Say: "update the agent CLIs", Tool: "fleet harness update", When: "a tool misbehaves after an upstream release", Default: "opt-in", Uses: []string{"cli.harness"}},
	{ID: "clara", Name: "Clara board", ADRs: []int{310}, Say: "share this work on the repo's board", Tool: "fleet clara", When: "people and agents share a repo", Default: "opt-in", Uses: []string{"cli.clara"}},
	{ID: "peer", Name: "peer fleets", ADRs: []int{294, 298}, Say: "send this to <person>'s fleet", Tool: "fleet peer", When: "work crosses to another person's fleet", Default: "opt-in", Uses: []string{"cli.peer"}},
	{ID: "connect", Name: "Claude Desktop admiral", ADRs: []int{159}, Say: "let Claude Desktop run the fleet", Tool: "fleet connect claude-desktop", When: "the user works from Claude Desktop", Default: "opt-in", Uses: []string{"cli.connect"}},
	{ID: "doctor", Name: "doctor", ADRs: []int{255, 309}, Say: "is fleet set up right?", Tool: "fleet doctor", When: "something does not work after setup", Default: "on", Uses: []string{"cli.doctor"}},
	{ID: "features", Name: "feature suggestions and adoption", ADRs: []int{335}, Say: "which fleet features am I not using?", Tool: "fleet tips features", When: "the user asks what fleet can do", Default: "on", Uses: []string{"cli.tips"}},
}

// FeatureByID returns the feature with that id.
func FeatureByID(id string) (Feature, bool) {
	i := slices.IndexFunc(Features, func(f Feature) bool { return f.ID == id })
	if i < 0 {
		return Feature{}, false
	}
	return Features[i], true
}

var adrRef = regexp.MustCompile(`ADR-(\d+)`)

// ChangelogADRs maps each ADR a changelog line names to the date of its
// oldest line: the `## YYYY-MM-DD` heading above it. Changelogs are newest
// first, so the last line seen wins.
func ChangelogADRs(md string) map[int]string {
	out := map[int]string{}
	date := ""
	for l := range strings.Lines(md) {
		if d, ok := strings.CutPrefix(l, "## "); ok && len(d) >= 10 {
			date = d[:10]
			continue
		}
		if date == "" || !strings.HasPrefix(l, "- ") {
			continue
		}
		for _, m := range adrRef.FindAllStringSubmatch(l, -1) {
			n, _ := strconv.Atoi(m[1])
			out[n] = date
		}
	}
	return out
}

// Since is the date the feature first shipped: the oldest changelog date of
// any of its ADRs, "" when the changelog names none.
func (f Feature) Since(dates map[int]string) string {
	s := ""
	for _, n := range f.ADRs {
		if d := dates[n]; d != "" && (s == "" || d < s) {
			s = d
		}
	}
	return s
}

// IsCLIFeature reports whether a CLI verb is a tip's or a registry
// feature's, so its use is worth recording.
func IsCLIFeature(cmd string) bool {
	if IsFeature(cmd) {
		return true
	}
	for _, f := range Features {
		if slices.Contains(f.Uses, "cli."+cmd) {
			return true
		}
	}
	return false
}

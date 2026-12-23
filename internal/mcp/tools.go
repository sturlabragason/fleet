package mcp

import (
	"slices"

	"github.com/sturlabragason/fleet/internal/fleet"
)

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func obj(required []string, props map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func strList(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

var confirmedProp = map[string]any{"type": "boolean", "description": "true only after the user explicitly said yes in chat"}

// modelParamDesc describes the spawn tools' model parameter; profilesTool
// is the tool that lists a profile's models.
func modelParamDesc(profilesTool string) string {
	return "a model id the profile's tool offers, in the tool's own ids (" + profilesTool + " with profile lists them, " +
		"e.g. gemini-4-hydrogen or claude-sonnet-5.5 for copilot, gemini-pro-orchestrator-neon or gemini-4-hydrogen-high for agy, sonnet for claude; " +
		"never gemini-3.8-flash or agy's flash tier). Checked against the tool's own list when it has an ACP server; a model it doesn't list is refused, " +
		"never swapped for another, and so is any model for a profile with no model flag (vibe). Default: the profile's (Opus for copilot and claude, " +
		"the tool's own for agy), at every effort. The model is kept across park, wake and resume."
}

// toolDefs are the admiral's tools. The built-in ones are all in this
// initializer, which runs before any init(), so an extension's Register sees
// every one of them; extension tools follow.
var toolDefs = slices.Concat(baseToolDefs, cliToolDefs, checkpointToolDefs, []tool{instructionsToolDef, routeToolDef}, admiralToolDefs, []tool{waitToolDef, batchToolDef, queryToolDef, helpToolDef})

var baseToolDefs = []tool{
	{"fleet_status", "List all agents: name, team, profile, driver (acp or tmux), status, progress (a 10-cell bar, percent and ETA: the agent's own progress line; Σ a leader's squad roll-up, ADR-237), running subagents, on_wall, age, spend so far, what it waits for, and where it runs (a where column, local or cluster:<context>, once an agent runs off this machine). Ends with the fleet-wide spend and a capacity line: the safe number of working agents from live RAM and CPU, what binds it and the cap in force (ADR-273). Start here. plan=NAME shows that plan's tasks instead (\"*\": every plan, ADR-203).", obj(nil, map[string]any{
		"plan": str("a plan name to show its tasks, or \"*\" for every plan")})},
	{"fleet_peek", "Show the last N lines (default 20, max 80) of one agent's screen, without box borders and blank runs (raw=true: as captured). last_message=true returns the agent's last reply from its session log instead. summary=true returns about 5 lines from a cheap model (what it is doing, what it waits for, any error) and costs a model call, so prefer it over long screens and don't poll it. Peek only for detail; fleet_info has the facts.", obj([]string{"name"}, map[string]any{
		"name": str("agent name"), "lines": map[string]any{"type": "integer", "description": "lines to return (default 20, max 80)"},
		"raw":          map[string]any{"type": "boolean", "description": "screen as captured, with borders"},
		"last_message": map[string]any{"type": "boolean", "description": "the agent's last reply from its session log (Copilot, Claude, ACP), at most 4000 chars; other tools get the end of the screen, headed (from the screen)"},
		"summary":      map[string]any{"type": "boolean", "description": "about 5 lines from a cheap model instead of screen text (cached per screen)"}})},
	{"fleet_send", "Send an ordinary prompt or follow-up text (pastes, presses Enter, re-presses it if the paste stays unsubmitted). Target exactly one of name, names or team; several targets get one line each. keys presses allowed keys instead of Enter (text+keys: paste, no Enter, then keys); text or keys to an agent on a prompt need confirmed=true (Enter would answer it). Refused while the user is composing in that pane: unsubmitted text in its input box (a focused pane with an empty box is fine; when the box can't be read, a key press there in the last 30 s or an interactive agent whose pane they have open also blocks): wait or ask the user; force=true types anyway. An agent closed in the last 24 h is refused with when it closed: resume=true resumes its last session with its card, team and owner, then sends text (queued over max_working). keys=[\"Enter\"] submits a pane showing \"unsubmitted input: [Paste …]\". Text to a working agent steers it now: the result says \"steered\" (added to its running turn, or for a tool that takes no input mid-turn, turn stopped and text sent with a note), \"queued\" (it gets it when the turn ends) or \"sent\" (it was idle). queue=true holds text for the end of the turn instead (an FYI or a next task). now=true: an ACP agent working with no progress and a queued prompt has its turn cancelled and the queue sent at once.", obj(nil, map[string]any{
		"name": str("agent name"), "names": strList("several agent names"), "team": str("send to every member of this team"),
		"text": str("text to send"), "keys": strList("key names: Enter, Escape, Up, Down, Left, Right, Tab, BTab, Space, BSpace, 1-9, y, n"),
		"confirmed": map[string]any{"type": "boolean", "description": "only when an agent is waiting on a prompt (text or keys would answer it), after the user said yes"},
		"force":     map[string]any{"type": "boolean", "description": "type even though the user is typing in that pane (it merges into their input and submits it); only after the user said so"},
		"resume":    map[string]any{"type": "boolean", "description": "name only, with text: the agent closed; resume its last session, then send"},
		"now":       map[string]any{"type": "boolean", "description": "ACP agents, no keys: cancel the running turn (it looks stuck) and send the prompts it holds plus text at once; text may be empty"},
		"queue":     map[string]any{"type": "boolean", "description": "text only: an ACP agent that is working gets it when its turn ends instead of being steered now"}})},
	{"fleet_answer", "Answer an agent's prompt: answer y/n, option N of a numbered menu, or label for a menu whose options are not numbered on screen (fleet_status lists the options either way). Ask the user first; set confirmed=true only after an explicit yes, and pass expect = the question the user confirmed, with the whole command it approves.", obj([]string{"name", "confirmed"}, map[string]any{
		"name": str("agent name"), "answer": map[string]any{"type": "string", "enum": []string{"y", "n"}, "description": "y = option 1, n = the first option starting with No; plain y/n when there is no menu"},
		"option": map[string]any{"type": "integer", "minimum": 1, "maximum": 9, "description": "menu option number; pass exactly one of answer, option or label"},
		"label":  str("text of the option to pick (part of it is enough, case-insensitive); for ❯ menus with no numbers on screen, e.g. \"Yes, I trust\""),
		"expect": str("the question the user confirmed (or part of it, or of the option label); when the prompt approves a command or path it must hold all of it as shown. Refused if the prompt on screen no longer matches, and an approve is refused while the command is cut off on screen"), "confirmed": confirmedProp})},
	{"fleet_info", "Facts about one agent: profile, team, driver (acp with its ACP server, or tmux), where it runs (local or cluster:<context>), the fleet version that started it, status and age, last activity, dir, its task card (goal, done-check and its verdict, result file), git (worktree, branch, dirty files, merged into main, commits ahead), session id, context %, spend so far, mode, and the profile's effort prefix when it has one. Prefer it to peeking.", obj([]string{"name"}, map[string]any{
		"name": str("agent name")})},
	{"fleet_spawn", "Start a new agent with a tool profile in a directory, optionally with a first prompt. Never spawn in the home directory: pass the repo or project dir, not $HOME (fleet moves a home-directory spawn to a scratch dir of its own and says so). In a git repo the agent gets its own worktree, <repo>.wt/<name> on branch fleet/<name>, and works there; pass worktree=false to put it straight in dir (e.g. a read-only task, or work that must land in the user's checkout). goal, check and result make a task card: fleet runs check in the agent's dir when it reports done and tells you whether it passed, and the agent is told to write the result file. effort sizes the worker process the agent is given: pick it per task. interactive=true for an agent the user will talk to directly: it is never auto-closed and reports progress, not done, until the user ends the session. route=NAME fills dir, profile, effort and the rest from that route (fleet_route); explicit arguments win. plan=TOML starts or resumes a plan named name instead of one agent (ADR-203). position (or first=true) sets the place in the spawn queue: for a new spawn, or alone with the name of a queued agent to reorder the queue (fleet_status shows queued #N).", obj([]string{"name"}, map[string]any{
		"name": str("short unique agent name"), "route": str("a request route from the brief (fleet_route): fills every argument you leave out and wraps prompt in the route's template"), "profile": str("tool profile, see fleet_profiles; default: the dir's [defaults] context_profiles entry, else [defaults] profile, else claude-copilot"), "dir": str("working directory (absolute); required unless the route has one"), "prompt": str("optional first prompt"),
		"worktree":    map[string]any{"type": "boolean", "description": "give the agent its own git worktree (default: the user's config, normally true)"},
		"goal":        str("task card: the goal in one line (shown on the tile and in fleet_info)"),
		"check":       str("task card: done-check shell command, run in the agent's dir when it reports done, keep it cheap: a build plus vet, e.g. \"go build ./... && go vet ./internal/x/...\", or a check that CI passed on the branch head (tests run in CI, ADR-69, ADR-149) (default: done_check, else merge_check, in the repo's .fleet/repo.toml; \"none\" for no check)"),
		"check_exit":  map[string]any{"type": "integer", "description": "exit code the done-check must return to pass (default 0)"},
		"result":      str("task card: result file the agent must write, relative to its dir (default result.md)"),
		"may":         mayProp,
		"interactive": map[string]any{"type": "boolean", "description": "the user will talk to this agent directly in its pane: never auto-closed, and told to report progress, not done, until the user ends the session"},
		"leader":      map[string]any{"type": "boolean", "description": "make it a leader: it gets squad tools and may spawn a squad of its own, whose reports come to it instead of you. Use for a job you want planned, split and summarised by one agent."},
		"driver":      map[string]any{"type": "string", "enum": []string{"tmux", "acp"}, "description": "how fleet runs the agent: tmux (the tool's own screen) or acp (the tool's ACP server under fleet acp-host: status, questions and sends over the protocol, no screen reading). Default: the user's config, else acp for every profile that runs copilot or agy (claude-copilot too) and tmux for the rest. Claude runs over acp only when asked (this field or the profile's config), never from [defaults]; vibe the same (vibe-acp)."},
		"effort":      map[string]any{"type": "string", "enum": []string{"light", "standard", "pro"}, "description": "how much process the agent is given. light: an errand or a quick read-only question (a few lines: stay in your dir, no secrets, report). standard: a contained change (plan, build and test, commit on its branch; no ADR, no review, no merge). pro: professional code work in this repo (the full playbook: worktree, failing test first, subagent review, pre-merge checklist, merge into local main). Default: pro with a worktree, light without one."},
		"model":       map[string]any{"type": "string", "description": modelParamDesc("fleet_profiles")},
		"mode":        str("starting mode the profile knows, e.g. autopilot (Copilot keeps working until it calls task_complete) or interactive. Default: the user's config, else the profile's default (copilot-fusion: autopilot)."),
		"plan":        str(planParamDesc),
		"position":    str("spawn queue place (ADR-269): " + fleet.QueuePlaces + ". On a queued agent named name: moves it there and changes nothing else. On a new spawn: where it queues if it has to wait."),
		"first":       map[string]any{"type": "boolean", "description": "position=top: if the spawn has to queue, it starts next"}})},
	{"fleet_sessions", "Find copilot/claude sessions the user started outside fleet, newest first: id | age | profile | dir | title | flags. Use before fleet_adopt, with the user's words as the query; if more than one fits, ask which. Never guess an id.", obj(nil, map[string]any{
		"query": str("optional words; every word must appear in title, dir, branch or id"), "limit": map[string]any{"type": "integer", "description": "max sessions (default 15)"}})},
	{"fleet_adopt", "Resume an existing session the user started outside fleet as a fleet agent. Pass session_id (full id or unique 8+ char prefix) or query (words that match exactly one session), not both. Refuses if the session is missing or still open elsewhere.", obj(nil, map[string]any{
		"session_id": str("session id from fleet_sessions"), "query": str("words matching exactly one session"), "profile": str("optional tool profile; default the suggested one"),
		"dir": str("optional working directory (absolute); default from the session"), "name": str("optional agent name; default base name of dir"),
		"driver": map[string]any{"type": "string", "enum": []string{"tmux", "acp"}, "description": "as for fleet_spawn: acp loads the session in the tool's ACP server, tmux resumes it in the tool's own screen. Default as for fleet_spawn."}})},
	{"fleet_profiles", "List tool profiles that fleet_spawn accepts, with their model support; with profile, the models that profile's tool offers for fleet_spawn's model.", obj(nil, map[string]any{"profile": str("optional profile: list the models its tool offers (fleet starts the tool's ACP server once, no prompt, no tokens; cached 10 minutes). Without it: every profile, whether it can select a model, and its default.")})},
	{"fleet_close", "Stop an agent and remove it from the board; names closes several behind one question, so close a batch in one call, not one call each. Ask the user first; set confirmed=true only after an explicit yes. The reply notes uncommitted or unmerged work in its dir. Closing a leader leaves its squad running and hands it back to you; squad=true closes its agents too.", obj([]string{"confirmed"}, map[string]any{
		"name": str("agent name"), "names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "several agents to close at once, one question for all"}, "confirmed": confirmedProp,
		"squad": map[string]any{"type": "boolean", "description": "for a leader: close its squad agents with it"}})},
	{"fleet_park", "Free RAM without losing work: park stops an idle agent's process but keeps it on the board with its session id; wake resumes that same session in the same directory, with its card, team and owner; wake also resumes an agent the board shows lost (its process ended in a reboot). Only an idle agent can be parked - working, waiting, prompted and pinned agents, and one with unsubmitted text in its input box, are refused. The memory guard parks the longest-idle agent by itself when free RAM runs low and reports it here: wake those when there is room. A wake refused for memory: park another, force=true only if the user insists.", obj([]string{"name"}, map[string]any{
		"name": str("agent name"), "action": map[string]any{"type": "string", "enum": []string{"park", "wake"}, "description": "park (default) or wake"},
		"force": map[string]any{"type": "boolean", "description": "wake even while free memory is still under the guard's floor"}})},
	{"fleet_wall", "Change the live wall: show or hide an agent pane, set the layout preset (1,2,4,6,9,m), hide_all to take every agent pane off the wall (agents keep running, the admiral stays), restore to put back the panes the last hide_all took off, or admiral_show/admiral_hide to put a non-main admiral's pane under main or take it out of the column (its process keeps running). \"wall full: …\" is a no-op: offer to hide a named pane, don't retry. Presenting (ADR-200): present_on when the user says they are sharing their screen (no agent can open the browser), present_off when done, present for the state and, once not presenting, the blocked URLs to hand to the user. Side panes (ADR-261): sidepane_open/sidepane_close name=<view> puts a live read-only view (board: the agents by status; `fleet sidepane ls` lists the rest) in a full-height column on the edge opposite the admiral, outside the wall's slots, or closes it; sidepane_fold folds that column to a thin strip (the panes keep running, the wall takes the space) and sidepane_unfold opens it again; panel_put/panel_remove/panel_list publish your own panel in the panels side pane, the fields of the agents' fleet_sidepane tool (ADR-281; panel_remove with owner removes any panel; targets per item and target for the heading make rows clickable, agent:<name>, session:<id>, url:<URL> or page:<name>, so the user jumps from a todo to its agent, ADR-287). Errands, run at once with no agent (ADR-263; use them before spawning): overview restarts the overview pane, up runs fleet up, layout re-applies the wall, refresh refreshes every status, deck shows the decision deck in the side column (ADR-305), open opens arg (an http(s) URL) in the user's browser unless presenting, pomodoro runs the user's pomodoro timer with arg start, pause, resume, skip, stop or status (ADR-286), timer starts, stops or shows the user's timewarrior timer with arg \"start <tag>... [N min ago|HH:MM]\", \"stop [N min ago|HH:MM]\" or \"status\" (ADR-301), ops lists these and the config ops, run runs config op op with arg.", obj([]string{"action"}, panelPropsWith(map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"show", "hide", "preset", "hide_all", "restore", "admiral_show", "admiral_hide", "present", "present_on", "present_off", "sidepane_open", "sidepane_close", "sidepane_fold", "sidepane_unfold", "panel_put", "panel_remove", "panel_list", "overview", "up", "layout", "refresh", "deck", "open", "pomodoro", "timer", "ops", "run"}}, "name": str("agent name for show/hide, admiral name for admiral_show/admiral_hide, view (board, panels, ...) for sidepane_open/sidepane_close, panel name for panel_put/panel_remove"), "preset": str("1, 2, 4, 6, 9 or m"),
		"arg": str("open: the URL; pomodoro, timer: the op's words; run: the op's {arg}"), "op": str("run: a [do.<name>] op from config.toml (ops lists them)"),
		"owner": str("panel_remove: the owner of another's panel (an agent name)")}))},
	{"fleet_team", "Teams: named, coloured groups of agents (one team per agent). list; create (team, optional color); delete; add/remove (team, agents; add moves agents from another team and creates the team if missing); color (team, color); send (team, text) to every running member (members on a prompt are skipped unless confirmed=true); show/hide (team) on the wall; close (team) every member - ask the user first, confirmed=true only after an explicit yes.", obj([]string{"action"}, map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"list", "create", "delete", "add", "remove", "color", "send", "show", "hide", "close"}},
		"team":   str("team name"), "agents": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "agent names for add/remove"},
		"color": str("team colour name of the theme (lane: purple, teal, cyan, lilac, aqua, slate) or #rrggbb"), "text": str("text for send"), "confirmed": confirmedProp})},
	{"fleet_note", "Save one line to the decisions log: a user decision, preference or promise, or a RAID entry starting risk:, assumption:, issue: or decision:. Survives an admiral reset. pin=true for a standing user rule: fleet_brief always shows pinned notes, not just the last 30; topic=<route> shows the pin with that route (fleet_route show) instead of in every brief, until=YYYY-MM-DD archives it after that day. rule=true also adds it to every new spawn's playbook. open=promise|ask|request (or text starting \"promise:\", \"ask:\", \"request:\") also makes it an open task (if the build has a todo store), listed in fleet_brief until done=<id> closes it or its close= fact holds. retire=<pin timestamp or text> retires a stale pin to pinned.archive.log (a decision note keeps the undo); with pin=true and text the new pin replaces it in the same call.", obj(nil, map[string]any{
		"text": str("the note, one line; with done, the outcome (optional)"), "agent": str("optional agent the note is about"), "restore": str("id of an archived task to open again (fleet_brief file=archived lists them)"),
		"open":   map[string]any{"type": "string", "enum": []string{"promise", "ask", "request"}, "description": "also an open task: your promise, your ask waiting on the user, or the user's request or question in flight"},
		"close":  str("with open: the fact that closes it, checked by fleet with the evidence noted on the task (ADR-308): timer:stopped, push:<repo dir>, agent:<name>, page:<id> or task:<uuid>; a decide-<id> page or a stop-the-timer ask in the text needs none"),
		"answer": str("with done: the user's answer to the ask, kept on the task with the question (ADR-308)"),
		"done":   str("id of an open task or queue item to close (the 8 characters in [ ]), page:<page> for an open page answer, or an agent's name to close its open question or blocked report you handled without a send"),
		"ctx":    str("the user's context for the task; default: from the agent's dir, else the configured default"),
		"pin":    map[string]any{"type": "boolean", "description": "a standing rule, always shown in fleet_brief"},
		"topic":  str("with pin: the route the pin is about; shown by fleet_route show, counted in fleet_brief"),
		"until":  str("with pin: last day the pin applies (YYYY-MM-DD); then it moves to pinned.archive.log"),
		"retire": str("a live pin's timestamp (2026-12-04T16:20) or a piece of its text matching exactly one pin: moves it to pinned.archive.log; with pin=true and text, the new pin replaces it"),
		"rule":   map[string]any{"type": "boolean", "description": "a rule every agent follows: added to the user's worker playbook layer (fleet rule); the text must quote the user's own words"}})},
	{"fleet_brief", "Start-of-session brief, kept under 12 KB: the last handoff, the pinned notes, unread report headlines, the agents, the request routes and the recent notes that fit. Each cut section names the tool with the rest. Call first in a fresh session, then fleet_status. file= reads instead of briefing: a tool reply your client saved to a file (\"saved to /…copilot-tool-output…\"; you have no other tool to read it) file=pinned for every pinned note, file=todo for every open item ranked, file=archived for the stale and superseded ones, or file=rules for the standing user rules every worker gets, in 8 KB pages from offset (each page names the next offset), or only the lines matching query.", obj(nil, map[string]any{
		"file":   str("the saved tool reply's full path, or pinned, todo, archived or rules"),
		"offset": map[string]any{"type": "integer", "description": "byte offset of the page to read (default 0)"},
		"query":  str("with file: only the lines containing this text, with their offsets; without file: only the brief's items containing every word")})},
	{"fleet_access", "List agent-to-agent access: the agent_mail policy, then every explicit pair with its state (pending, granted, denied), who asked, who decided and why. limit=N adds the last N messages between agents.", obj(nil, map[string]any{
		"limit": map[string]any{"type": "integer", "description": "also show the last N agent-to-agent messages"}})},
	{"fleet_access_decide", "Grant, deny or revoke access between two agents. Ask the user first; set confirmed=true only after an explicit yes.", obj([]string{"a", "b", "action", "confirmed"}, map[string]any{
		"a": str("agent name"), "b": str("agent name"), "action": map[string]any{"type": "string", "enum": []string{"grant", "deny", "revoke"}}, "confirmed": confirmedProp})},
	reportsToolDef,
	{"fleet_handoff", "Write a handoff and get replaced by a fresh admiral in a few seconds. Write it like a compaction: what the user is doing now, what is in flight and what you do when it reports, what the user can act on right now, and what you promised next; not agent statuses. Put each open question, ask and promise in open_items too, so it becomes a task the next brief lists and a box on the todo list; an ask the user cannot act on until an agent finishes is a promise to relay, not an ask.", obj([]string{"summary"}, map[string]any{
		"summary":    str("what the next admiral must know"),
		"open_items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "one per item: \"request: <the user's question or request in flight>\", \"ask: <waiting on the user>\" or \"promise: <what you promised>\""}})},
	{"fleet_admiral_profile", "Switch the admiral (you) to another tool profile, e.g. claude-personal; same profile = restart and resume this chat. Only when the user asks. You are replaced in a few seconds; pass a summary of open questions, promises and plans in flight.", obj([]string{"profile"}, map[string]any{
		"profile": str("tool profile, see fleet_profiles"), "summary": str("optional handoff for the next admiral")})},
	adrToolDef,
}

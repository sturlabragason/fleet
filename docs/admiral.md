# The admiral

The admiral is an ordinary agent in the left pane of `fleet up`. It steers the fleet through MCP tools served by `fleet mcp`. It is not special inside fleet: it runs from a profile like any other agent, and you can throw it away and start it again without losing anything, because fleet's state is in tmux and `~/.fleet/`.

It was called the supervisor until ADR-26. The old names still work (`fleet supervisor`, `FLEET_SUPERVISOR_PROFILE`). Its working directory moved from the repo's `supervisor/` to `~/.fleet/admiral` (ADR-93).

## How it starts

- Profile: `copilot`, unless you pass `fleet up --admiral-profile NAME`, set `FLEET_ADMIRAL_PROFILE`, pick one with `Alt-P`, or put an `[admiral]` entry in your config (see [examples/config.toml.example](../examples/config.toml.example)). Any profile works, including `fake`.
- Directory: `~/.fleet/admiral` (`~/.fleet/admirals/<name>` for another admiral), or `FLEET_ADMIRAL_DIR`. It is outside any git checkout on purpose: Copilot puts the cwd's git state in its prompt, so a merge in the repo would reset the admiral's prompt cache (ADR-93). A Claude admiral resumed from before that change resumes in the old `supervisor/` dir, where Claude keeps its session.
- No config file is needed. `fleet up` passes the MCP server on the command line: `--mcp-config` with an inline JSON for claude profiles, `--available-tools fleet --allow-tool fleet` for copilot ones.
- Both families see only the fleet tools. Copilot gets `--available-tools fleet`. Claude gets `--tools ""`, which removes every built-in tool (Bash, Read, Edit, Write, Agent, ...), plus `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1` and `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`, the match of Copilot's `--no-custom-instructions`. The admiral keeps its memory with `fleet_note` (ADR-135). agy and vibe admirals get no fleet MCP tools and keep their shell.
- Its rules (tools only, short replies, the confirmation rule) live in `internal/mcp/instructions.md`, built into the binary and sent as the MCP server's instructions; a Claude admiral gets them as a system prompt file instead, since Claude cuts MCP instructions at about 4 KB (ADR-86). Every fleet command maps to an admiral tool or a reason it has none in `internal/mcp/parity.go`.
- With a `copilot` profile, `fleet up` starts it lean: `--no-custom-instructions --allow-all-mcp-server-instructions --disable-builtin-mcps`, plus `--disable-mcp-server` for each server in `~/.copilot/mcp-config.json`. It sees only the fleet tools: no shell, no file reading, and about 8k input tokens per turn instead of ~160k.

- Remote Control (claude admirals): `remote_control = true` under `[admiral]` (or a list of admiral names, `["main"]`) starts the admiral with `--remote-control="fleet admiral"` on every start, reset, swap and resume, so the Claude app keeps reaching it. The flag goes on the admiral's launch only: workers share the profile, and each would register its own remote session. The border shows `rc on` or `rc off`, read from Claude's own process file (`sessions/<pid>.json`, `bridgeSessionId`), and `fleet doctor` warns when it is off (ADR-309).

`fleet admiral` prints its profile, session id and context fill; `fleet admiral reset` replaces it with a fresh chat, `fleet admiral profile NAME` swaps the tool.

To answer one earlier admiral message, press `Alt-r` (`fleet admiral reply`): a popup lists its last 20 replies, newest first, read from the tool's session log (Copilot `events.jsonl`, Claude session `.jsonl`; other tools: the blocks on its screen). Type words to filter, or a todo or report id to quote that item. ⏎ pastes `[re #N, HH:MM]` and at most 8 `>` lines of it into the admiral's input box, unsent; type your answer under it (ADR-189).

To use a tool fleet doesn't start itself, register `fleet mcp --admiral main` (or another admiral's name) as a stdio MCP server in that tool's own config. Without `--admiral`, a server outside an admiral pane can't tell which admiral it serves: reads work, changes are refused.

## MCP tools

`fleet mcp` speaks MCP (protocol `2025-06-18`) over stdin/stdout.

| Tool | Arguments | What it does |
|---|---|---|
| `fleet_status` | none | Table of agents: name, team, profile, driver (acp or tmux), status, subagents, on wall, age, spend so far, what it waits for; ends with the fleet-wide spend |
| `fleet_info` | `name` | One agent in detail: driver (acp with its ACP server, or tmux), the fleet version that started it, dir, git state, session id, context %, spend so far, mode |
| `fleet_peek` | `name`, `lines` (max 80), `raw`, `last_message` | Last lines of the agent's screen, or its last reply from the session log |
| `fleet_send` | `name` / `names` / `team`, `text`, `keys`, `confirmed`, `force` | Paste a prompt and press Enter, or press keys; refused while you are typing in that pane unless `force` (ADR-61) |
| `fleet_answer` | `name`, `answer` (`y`/`n`) or `option` N, `expect`, `confirmed` | Answer a y/n prompt or a numbered menu |
| `fleet_spawn` | `name`, `profile`, `dir`, `prompt`, `worktree`, `effort`, `leader`, `interactive`, `route` | Start an agent; in a git repo it gets its own worktree `<repo>.wt/<name>` on branch `fleet/<name>` (`worktree: false` spawns straight into `dir`). `effort` sizes the worker playbook: `light` (errand), `standard` (contained change), `pro` (full process); default `pro` with a worktree, `light` without. `leader: true` lets it run its own squad. `interactive: true` for an agent you will talk to directly: never auto-closed, reports progress until you end the session (ADR-61). `route: NAME` fills what you leave out from that request route, `dir` included (ADR-120) |
| `fleet_route` | `action` (`list`, `show`, `set`, `rm`), `name`, `fields`, `reason` | Request routes in `~/.fleet/routes.toml`: where and how a recurring kind of request runs. `set` creates or corrects one and logs it to `decisions.log` (§6.14, ADR-120) |
| `fleet_adopt` | `session_id` or `query`, optional `profile`, `dir`, `name` | Resume a session started outside fleet |
| `fleet_sessions` | `query`, `limit` | Copilot/Claude sessions started outside fleet, newest first |
| `fleet_profiles` | none | Profiles and their command lines |
| `fleet_close` | `name`, `confirmed`, `squad` | Stop the agent and remove it from the board; for a leader, `squad: true` closes its agents too |
| `fleet_wall` | `action`, `name` or `preset` | Change the wall |
| `fleet_team` | `action`, `team`, `agents`, `color`, `text`, `confirmed` | Teams: list, create, delete, add, remove, color, send, show, hide, close |
| `fleet_reports` | `all`, `limit` | What agents reported (done, blocked, question, progress); unread first, marked read |
| `fleet_access` | `limit` | Who may message whom, and recent agent-to-agent messages |
| `fleet_access_decide` | `a`, `b`, `action`, `confirmed` | Grant, deny or revoke that |
| `fleet_note` | `text`, `agent`, `pin` | Append a line to `~/.fleet/decisions.log`; `pin` also keeps it in every `fleet_brief` (`~/.fleet/pinned.log`) |
| `fleet_brief` | none | Last handoff (its open items re-checked against live agents), open items split into what needs the user now, what waits on an agent and the rest (ADR-290), pinned notes, the request routes (name and trigger only), recent notes, then the status table. A fresh admiral calls this first |
| `fleet_handoff` | `summary` | Write a handoff and get replaced by a fresh admiral |
| `fleet_admiral_profile` | `profile`, `summary` | Switch the admiral to another tool profile |
| `fleet_park` | `name`, `action` (`wake`), `force` | Stop an idle agent to free RAM, kept on the board; `wake` resumes it |
| `fleet_takeover` | `name`, `acp` | Move an idle ACP agent into the tool's own screen; `acp` hands it back (ADR-82) |
| `fleet_wait` | `agents`, `timeout_s` | Block until a report or message arrives |
| `fleet_adr` | `action`, `dir`, `agent` | Claim, list or release ADR numbers for a repo (ADR-50) |
| `fleet_touching` | `dir`, `files`, `graph` | Files other worktrees change: merge order; `graph` adds code one dependency away |
| `fleet_worktrees` | `dir`, `prune`, `confirmed` | Leftover agent worktrees; `prune` removes merged, clean ones |
| `fleet_branches` | `dir`, `prune`, `confirmed` | `fleet/` branches on origin; `prune` deletes merged ones (ADR-87) |
| `fleet_changes` | `limit` | Running version and latest changelog lines |
| `fleet_instructions` | none | Current instructions text and its hash (ADR-102) |
| `fleet_admirals` | none | The admirals on this fleet |
| `fleet_admiral_add` | `name`, `profile` | Start another admiral beside main |
| `fleet_handover` | `name`, `to` | Give one of your agents to another admiral |
| `fleet_msg_send`, `fleet_inbox` | `to`, `text` / `all`, `limit` | Message other admirals; read their messages |
| `fleet_access_request`, `fleet_access_respond`, `fleet_access_revoke` | `to`/`from`/`name`, … | Access between admirals |

## Squads

A leader is an ordinary agent with one extra right: it runs a small squad of its own (DESIGN §6.11, ADR-53). Spawn one with `fleet_spawn(..., leader: true)` or `fleet spawn --leader`.

| Tool | Arguments | What it does |
|---|---|---|
| `fleet_squad_spawn` | `name`, `profile`, `dir`, `prompt`, `worktree`, `effort`, `card` | Start an agent of the leader's own squad, with the same worktrees, task cards and playbook as an admiral spawn |
| `fleet_squad_profiles` | none | Profiles the leader may spawn from |
| `fleet_squad_status` | none | The leader's agents: status, age, what each waits for, last report |
| `fleet_squad_info` | `name` | One of its agents in detail |
| `fleet_squad_peek` | `name`, `lines`, `raw` | Last lines of one of its agents' screens |
| `fleet_squad_send` | `name` (or `*`), `text` | Prompt one of its agents. Refused when that agent sits on a permission prompt |
| `fleet_squad_reports` | `all`, `limit` | Its agents' reports, without marking them read (`fleet_inbox` does that) |
| `fleet_squad_close` | `name` (or `*`), `confirmed` | Stop one of its agents; the first call is refused and names any uncommitted or unmerged work |

Every tool that names an agent refuses a name outside the squad. A squad agent's `fleet_report` lands in the leader's inbox and wakes the leader's pane the way reports wake the admiral; the admiral sees the leader's summary, not the squad's. `fleet_status` has a `squad` column, and the overview marks a leader `▲`. Caps: `[squad] max_members` (4) and `max_depth` (1, so a squad agent cannot itself lead); `max_working`, spend and the memory guard count squad agents like any other agent.

A leader may not answer a permission prompt, merge, push or apply infrastructure: those escalate squad → leader → admiral → you.

## Confirmation rule

`fleet_answer`, `fleet_close`, `fleet_squad_close`, `fleet_access_decide`, `fleet_team` `close`, and any `fleet_send` to an agent already sitting on a prompt refuse to run unless `confirmed=true`. The instructions tell the admiral to ask you in one line first, for example "Answer y to web-nav (run `make test`)?", and to set the flag only after an explicit yes. `fleet_answer` also takes `expect`, the question you confirmed: if the prompt on screen has changed, the call is refused.

Beyond `expect`, this is enforced in code only to the extent that the flag has to be set. The model sets it, so the real safeguard is the instruction plus your reply. Ordinary prompts through `fleet_send` need no confirmation. A merge, main push or release that the agent's card `may` allows (`merge-local`, `push-main`, `release`) needs no question: green CI on the branch head and `fleet merge`'s checks are the gate, and once such a batch has merged the admiral starts one publisher for it (ADR-129). The instructions still tell the admiral to ask before any other merge or push to a shared branch, any infrastructure apply and any write to an external or shared tracker.

Planned ([DESIGN.md §8, ADR-9](../DESIGN.md#14-decisions-adrs)): risky actions shown as approval cards in the TUI, and a blue flash on tiles the admiral acts on.

## Keeping its context small

`fleet_peek` returns at most 80 lines, and the instructions ask the admiral to peek only when needed. Planned: `peek` returns a ~5-line summary from a cheap model instead of raw text.

Fleet doesn't compact the admiral's chat; it replaces it ([DESIGN.md §6.5, ADR-11](../DESIGN.md#65-supervisor-memory-notes-handoff-context-meter-r11)):

- The admiral records decisions, your preferences and promises with `fleet_note`, and pins your standing rules so they stay in every brief.
- Its context fill is read from the tool's own session log and shown on the pane border (`admiral · ctx 34%`, green/yellow/red) and by `fleet admiral`.
- At 70% (`FLEET_ADMIRAL_HANDOFF_PCT`) or 80k tokens (`FLEET_ADMIRAL_HANDOFF_TOKENS`, 0 = off), whichever comes first, every fleet tool result ends with a warning; past about 80k every wake re-reads a long, mostly stale context (ADR-93). The admiral then calls `fleet_handoff` with a compaction-style summary: what the user is doing now, what is in flight, what the user can act on now and what it promised next. Fleet respawns the pane with a new session whose first prompt is to call `fleet_brief`.
- If the admiral lets the warning go unheeded, fleet resets it with a handoff itself at 75% (`FLEET_ADMIRAL_FORCE_PCT`, 0 = off), once per session, before the tool compacts on its own near 80%. A reset with no handoff from the admiral carries a handoff built from its transcript (ADR-302).
- `Alt-R` (tmux), `R` (overview) or `fleet admiral reset` does the same by hand, after a y/n prompt. The old session isn't deleted: `copilot --resume <id>` still opens it.
- A profile swap to a fresh admiral that wrote no handoff builds one from the old transcript inside the handoff budget (`FLEET_HANDOFF_BUDGET`, bytes, default 4096): `## Original request` and `## New instruction` word for word, `## Recent turns` newest first with each call's outcome on one line until the budget runs out, and `## Full log` with the transcript's path (ADR-256).

Agents are not affected: they live on the board and in tmux, not in the admiral's chat.

## Claude Desktop

Claude Desktop can be a second admiral, `desktop`, with its own agents and reports (ADR-159):

```sh
fleet connect claude-desktop --print   # show the config it would write
fleet connect claude-desktop           # write it (the old file is backed up first)
```

Then quit Claude Desktop completely and open it again. It finds the config in `~/Library/Application Support/Claude/` on macOS and `~/.config/Claude/` on Linux (Anthropic's beta build for Ubuntu and Debian; other distributions need a repackage of it); `--config PATH` points elsewhere. Your other MCP servers stay. `fleet connect claude-desktop --remove` takes fleet out again; `fleet admiral close desktop` then hands its agents to main.

What is different from a tmux admiral:

- Nothing types into Desktop. Reports wait until the chat calls `fleet_reports` or `fleet_wait` (at most 50 s per call there), and every tool result says how many are unread.
- No handoff or profile swap: start a new chat instead. `fleet_note` keeps what should outlive the chat.
- Spawning needs the tmux fleet up (`fleet up`).

## Try it without tokens

`fleet up --admiral-profile fake` puts a fake agent in the admiral pane, and `fleet spawn --fake <name>` starts fake workers that cycle through states and print scripted work; `fleet send <name> "!wait"` (or `!work`, `!error`, `!done`) holds one in a state. To exercise the MCP server directly:

```sh
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fleet_status","arguments":{}}}' \
  | fleet mcp
```

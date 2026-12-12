package tools

// AutoMode is the canonical starting mode that means "run every tool call
// without asking". Each tool spells it differently (`--allow-all --autopilot`,
// `--permission-mode bypassPermissions`, `--dangerously-skip-permissions`,
// `--auto-approve`), so every built-in profile maps this one name to its own
// flag and `mode = "auto"` in the local preferences covers the whole fleet
// (ADR-56).
const AutoMode = "auto"

// ClaudeACPVersion pins the Claude ACP adapter (ADR-76). It releases daily,
// with breaking changes, so bump it on purpose: see DESIGN.md ADR-76 for the
// steps and TestClaudeACPLive for the check.
const ClaudeACPVersion = "0.115.0"

// Models for the built-in Claude profiles (ADR-63). The claude CLI takes the
// alias "opus", which always resolves to the newest model, so it never
// drifts; its subagents inherit it (ADR-100). The Copilot CLI needs an exact id, so CopilotClaudeModel
// is the one place to bump it; a test fails if a built-in or example profile
// pins anything else.
const (
	CopilotClaudeModel = "claude-opus-5.5"
	ClaudeModel        = "opus"
)

// copilotModels and claudeModels are the model keys of the built-in
// profiles of each tool. Their default is Opus (ADR-100), so a Copilot
// profile that names no model is pinned to CopilotClaudeModel; a spawn may
// name any other model the tool offers (ADR-112). Copilot's ACP session offers Fusion only as "auto" and refuses
// --reasoning-effort with it (ADR-318).
const copilotModels = `model_args = ["--model", "{model}"]
default_model = "` + CopilotClaudeModel + `"
model_aliases = { fusion = "auto" }
model_drop_args = { auto = "--reasoning-effort" }`

// copilotFusionModels is copilotModels with Copilot Fusion as the default:
// the CLI's "fusion" is the id "auto" (ADR-318).
const copilotFusionModels = `model_args = ["--model", "{model}"]
default_model = "auto"
model_aliases = { fusion = "auto" }
model_drop_args = { auto = "--reasoning-effort" }`

const claudeModels = `model_args = ["--model", "{model}"]
default_model = "` + ClaudeModel + `"
acp_model_env = "ANTHROPIC_MODEL"`

// copilotLean are the Copilot CLI built-in tools no fleet agent uses, plus
// its built-in GitHub MCP server (ADR-60). Their schemas are sent on every
// model call, so a fresh agent starts about 20k tokens lighter without them.
// Nothing here is used by fleet's MCP or a worker playbook.
const copilotLean = "--excluded-tools run_dynamic_workflow dynamic_workflows_manage sql session_store_sql " +
	"store_memory vote_memory list_canvas_capabilities open_canvas invoke_canvas_action manage_schedule " +
	"read_resource semantic_code_search"

// copilotNoAgents also drops the subagent tools: only pro and a leader
// review with a subagent or delegate.
const copilotNoAgents = " task read_agent list_agents write_agent"

// copilotWorker drops the built-in image_generation tool from every level but
// leader: no worker called it in 30 days and its schema costs about 1.5 KB a
// call (harness-slim finding 21). A worker that needs an image asks the user.
const copilotWorker = " image_generation"

// copilotSkills lists skills by embedding lookup instead of all of them in
// every prompt (ADR-195). Copilot keeps the choice in its own config.
const copilotSkills = " --dynamic-retrieval skills=on"

// copilotEnv raises Copilot's skill listing budget. Copilot counts each
// skill's whole <skill> block against SKILL_CHAR_BUDGET (default 15,000
// chars) and lists the rest by name only; 80,000 keeps about 170 skills
// whole (ADR-321).
const copilotEnv = `env = { SKILL_CHAR_BUDGET = "80000" }`

// copilotContext is the context_args table shared by the Copilot profiles.
// --disable-builtin-mcps comes after --excluded-tools, which takes every
// argument up to the next flag. A light errand also thinks less (ADR-195).
const copilotContext = `context_args = { light = "` + copilotLean + copilotNoAgents + copilotWorker + ` --disable-builtin-mcps --reasoning-effort low` + copilotSkills + `", ` +
	`standard = "` + copilotLean + copilotNoAgents + copilotWorker + ` --disable-builtin-mcps` + copilotSkills + `", ` +
	`pro = "` + copilotLean + copilotWorker + ` --disable-builtin-mcps` + copilotSkills + `", ` +
	`leader = "` + copilotLean + ` --disable-builtin-mcps` + copilotSkills + `" }`

// claudeContext caps Claude's 1M window at 250k before it compacts, so a
// long session stops re-reading half a million tokens a call, and runs a
// light errand at low effort (ADR-195).
const claudeContext = `context_args = { light = "--effort low --autocompact 250000", standard = "--autocompact 250000", pro = "--autocompact 250000", leader = "--autocompact 250000" }`

// claudeWorkerEnv keeps a worker from fetching the user's claude.ai
// connectors (Gmail, Google Drive and the like): 0 calls in 139 worker
// sessions (harness-slim finding 19). Leaders and interactive agents keep
// them. ENABLE_CLAUDEAI_MCP_SERVERS=false is Claude Code's documented switch
// (code.claude.com/docs/en/mcp, "Disable claude.ai connectors").
const claudeWorkerEnv = `worker_env = { ENABLE_CLAUDEAI_MCP_SERVERS = "false" }`

// copilotNote is the copilot family's prompt_note (ADR-156). Its first
// sentence names a check the model can make itself: workers whose fleet
// tools were already callable spent a call on tool_search_tool (harness-slim
// finding 20), but some sessions do defer them.
const copilotNote = "Copilot: only if `fleet-peer-fleet_report` is not a callable tool yet (deferred), load the fleet tools in your first response with one `tool_search_tool` call, pattern `^fleet-peer-fleet_`; else skip it. " +
	"In autopilot, end every turn with `task_complete` (it only ends the turn; a reply resumes you): a done, blocked or question `fleet_report` goes in the same response, never one after the other, and so does a turn that waits on a peer, CI or a subagent. " +
	"Answer the nudge that the task is not marked complete with `task_complete`, not another reply."

// Defaults are the built-in profiles. {fleet} is the fleet executable, {name}
// the agent name, {peer_mcp}/{peer_mcp_claude} the agent's peer MCP config,
// {hooks} its status-hook settings and {plugin} its fleet plugin dir.
//
// Every profile defines the AutoMode ("auto") mode; see its documentation.
const Defaults = `
[copilot]
command = "copilot"
prompt_args = ["-i", "{prompt}"]
mode_args = { auto = "--allow-all --autopilot", autopilot = "--allow-all --autopilot", plan = "--plan", interactive = "--mode interactive" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.copilot/session-state/{id}"
subagent_log = "~/.copilot/session-state/{id}/events.jsonl"
patterns = "copilot"
family = "copilot"
peer_args = ["--additional-mcp-config", "{peer_mcp}"]
plugin_args = ["--plugin-dir", "{plugin}"]
plugin_mcp = true
user_mcp_config = "~/.copilot/mcp-config.json"
user_mcp_off = ["--disable-mcp-server", "{server}"]
acp = ["--acp"]
acp_mode_args = { auto = "--allow-all", autopilot = "--allow-all" }
acp_modes = { auto = "#autopilot", autopilot = "#autopilot", interactive = "#agent" }  # mode config option values by suffix (ADR-228)
driver = "acp"
prompt_note = "` + copilotNote + `"
readonly_args = ["--deny-tool=shell", "--deny-tool=write"]
` + copilotEnv + `
` + copilotContext + `
` + copilotModels + `

[claude-copilot]
command = "copilot"
args = ["--model", "` + CopilotClaudeModel + `", "--allow-all"]
prompt_args = ["-i", "{prompt}"]
mode_args = { auto = "--allow-all --autopilot", autopilot = "--allow-all --autopilot", plan = "--plan", interactive = "--mode interactive" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.copilot/session-state/{id}"
subagent_log = "~/.copilot/session-state/{id}/events.jsonl"
patterns = "copilot"
family = "copilot"
peer_args = ["--additional-mcp-config", "{peer_mcp}"]
plugin_args = ["--plugin-dir", "{plugin}"]
plugin_mcp = true
user_mcp_config = "~/.copilot/mcp-config.json"
user_mcp_off = ["--disable-mcp-server", "{server}"]
acp = ["--acp"]
acp_mode_args = { auto = "--allow-all", autopilot = "--allow-all" }
acp_modes = { auto = "#autopilot", autopilot = "#autopilot", interactive = "#agent" }  # mode config option values by suffix (ADR-228)
prompt_note = "` + copilotNote + `"
readonly_args = ["--deny-tool=shell", "--deny-tool=write"]
` + copilotEnv + `
` + copilotContext + `
` + copilotModels + `

[copilot-fusion]
command = "copilot"
default_mode = "autopilot"
prompt_args = ["-i", "{prompt}"]
mode_args = { auto = "--allow-all --autopilot", autopilot = "--allow-all --autopilot", plan = "--plan", interactive = "--mode interactive" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.copilot/session-state/{id}"
subagent_log = "~/.copilot/session-state/{id}/events.jsonl"
patterns = "copilot"
family = "copilot"
peer_args = ["--additional-mcp-config", "{peer_mcp}"]
plugin_args = ["--plugin-dir", "{plugin}"]
plugin_mcp = true
user_mcp_config = "~/.copilot/mcp-config.json"
user_mcp_off = ["--disable-mcp-server", "{server}"]
acp = ["--acp"]
acp_mode_args = { auto = "--allow-all", autopilot = "--allow-all" }
acp_modes = { auto = "#autopilot", autopilot = "#autopilot", interactive = "#agent" }  # mode config option values by suffix (ADR-228)
driver = "acp"
prompt_note = "` + copilotNote + `"
readonly_args = ["--deny-tool=shell", "--deny-tool=write"]
` + copilotContext + `
` + copilotFusionModels + `

[claude]
command = "claude"
args = ["--model", "` + ClaudeModel + `", "--exclude-dynamic-system-prompt-sections"]
prompt_args = ["{prompt}"]
mode_args = { auto = "--permission-mode bypassPermissions", accept-edits = "--permission-mode acceptEdits", plan = "--permission-mode plan", bypass = "--permission-mode bypassPermissions" }
launch_id = ["--session-id", "{id}"]
resume = ["--resume", "{id}"]
session_path = "~/.claude/projects/*/{id}.jsonl"
peer_args = ["--mcp-config", "{peer_mcp_claude}"]
user_mcp_config = "~/.claude.json"
user_mcp_off = ["--disallowedTools=mcp__{server}"]
hook_args = ["--settings", "{hooks}"]
plugin_args = ["--plugin-dir", "{plugin}"]
patterns = "claude"
family = "claude"
effort_prefix = "ultrathink"
acp_command = ["npx", "-y", "@agentclientprotocol/claude-agent-acp@` + ClaudeACPVersion + `"]
acp_modes = { default = "default", auto = "bypassPermissions", bypass = "bypassPermissions", accept-edits = "acceptEdits", plan = "plan" }
acp_env = { CLAUDE_CODE_EXECUTABLE = "{command_path}", ANTHROPIC_MODEL = "` + ClaudeModel + `" }
acp_mcp = "session"
acp_meta = "claude"
acp_unset_env = ["ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"]
readonly_args = ["--disallowedTools=Bash,Edit,Write,NotebookEdit"]
` + claudeContext + `
` + claudeWorkerEnv + `
` + claudeModels + `

[agy]
command = "agy"
mode_args = { auto = "--dangerously-skip-permissions", accept-edits = "--mode accept-edits", plan = "--mode plan" }
resume = ["--conversation", "{id}"]
patterns = "agy"
family = "agy"
model_args = ["--model", "{model}"]
acp = ["acp"]
acp_mode_args = { auto = "--dangerously-skip-permissions" }
acp_steer = "prompt"  # a prompt mid-turn joins the running turn (agy 1.5.9, ADR-158)
driver = "acp"

[vibe]
command = "vibe"
mode_args = { auto = "--auto-approve", smart-approve = "--smart-approve", ask = "--agent ask" }
resume = ["--resume", "{id}"]
patterns = "vibe"
family = "vibe"
acp_command = ["vibe-acp"]
acp_modes = { auto = "auto-approve", accept-edits = "accept-edits", ask = "ask" }
acp_mcp = "session"

[pi]
command = "pi"
prompt_args = ["--", "{prompt}"]
mode_args = { auto = "" }
launch_id = ["--session-id", "{id}"]
resume = ["--session", "{id}"]
session_path = "~/.pi/agent/sessions/*/*_{id}.jsonl"
patterns = "pi"
family = "pi"
plugin_args = ["-e", "{plugin}/fleet-state.ts"]
plugin_mcp = true
model_args = ["--model", "{model}"]

[kagent]
command = "{fleet}"
family = "kagent"
acp_command = ["{fleet}", "kagent", "acp"]
mode_args = { auto = "" }
acp_mode_args = { auto = "" }
driver = "acp"

[fake]
command = "{fleet}"
args = ["fakeagent", "{name}"]
mode_args = { auto = "" }
patterns = "fake"
family = "fake"
ready = "fakeagent .+ ready"
acp = ["--acp"]
acp_steer = "prompt"  # the fake steers on a second prompt, like agy
acp_mode_args = { auto = "" }
`

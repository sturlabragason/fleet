package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fake"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/team"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
)

// loadTheme reads the user's theme files and applies [defaults] theme from
// config.toml, once, before anything renders (ADR-55, ADR-201). An unknown
// name stops fleet, a theme file that does not load falls back to the
// default; a config file that does not parse is left to the command
// that needs it to report, and a theme file's problems to fleet doctor.
func loadTheme() error {
	p, err := prefs.Load()
	if err != nil {
		return nil //nolint:nilerr // a config that does not parse is reported by the command that needs it
	}
	probs, err := theme.LoadDir(prefs.ThemeDir())
	if err != nil {
		logx.For("theme").Warn("user themes not read", "err", err)
	}
	name := strings.ToLower(strings.TrimSpace(p.Theme()))
	if _, ok := theme.Get(name); !ok && probs[name] != nil {
		// The file is there but does not load: draw the default so fleet
		// doctor can still run and say why.
		logx.For("theme").Warn("theme file does not load, using the default", "theme", name, "problems", probs[name])
		name = ""
	}
	return theme.Load(name)
}

var usage = `usage:
  fleet up                                  start/attach the fleet (admiral + overview + wall); the mark
                                            animates while it starts (any key skips; --no-anim stills it)
  fleet [--admiral-profile NAME] up [--no-attach]
                                            run the admiral under profile NAME (alone: fleet up); default
                                            $FLEET_ADMIRAL_PROFILE, last choice, [admiral] profile, copilot
  fleet up --monitors 2                     two screens: the admiral here, overview + wall in a new
                                            terminal window ($FLEET_TERMINAL picks it); --monitors 1 undoes it
  fleet wall attach                         show the overview + wall in this terminal (the second screen)
  fleet ui                                  run the overview TUI in this terminal
  fleet spawn [--worktree|--no-worktree] [--leader] [--interactive] [--effort LEVEL] [--admiral NAME] <name> <profile> [dir] ["prompt"]
             [--driver tmux|acp] [--model MODEL] [--goal "one line"] [--check "cmd"] [--check-exit N] [--result FILE]
                                            in a git repo the agent gets its own worktree,
                                            <repo>.wt/<name> on branch fleet/<name> (worktree in
                                            config.toml turns it off; --no-worktree for one spawn);
                                            --goal/--check/--result give it a task card: fleet runs
                                            the check in its dir when it reports done and tells the
                                            admiral pass or fail, and the agent is told to write the
                                            result file (default result.md, or result-<name>.md
                                            when the agent has no worktree of its own);
                                            --effort light|standard|pro sizes the worker playbook
                                            (default: pro with a worktree, light without one);
                                            --model runs any model the profile's tool offers (fleet models
                                            <profile> lists them; a model the tool doesn't list is refused,
                                            a profile with no model flag refuses any; default: the profile's,
                                            Opus for copilot and claude);
                                            --driver acp runs the tool's ACP server under fleet acp-host
                                            instead of its screen (copilot, claude-copilot, agy, fake),
                                            --driver tmux the tool's own screen; default: driver in
                                            config.toml, else acp for profiles running copilot or agy
                                            (claude-copilot too), tmux otherwise;
                                            --leader makes it a leader: it gets squad tools, spawns a
                                            squad of its own and its agents report to it, not to the
                                            admiral ([squad] max_members, max_depth in config.toml);
                                            --interactive: the user talks to it directly, so it is
                                            never auto-closed and reports progress, not done;
                                            queued instead when max_working agents are busy;
                                            the overview TUI starts it when a slot frees;
                                            --first queues it at the top, --position P anywhere
                                            (as fleet queue)
  fleet spawn --fake [--driver acp] <name> [dir]
                                            shorthand for profile "fake"
  fleet spawn --route ROUTE [flags] <name> ["task"]
                                            spawn through a route in ~/.fleet/routes.toml, as
                                            fleet_spawn route= does: it fills dir, profile, effort,
                                            model, check, worktree, may and the prompt template;
                                            flags win (for systemd timers, ADR-210)
  fleet run [--admiral NAME] <plan.toml>    start a plan: [task.<name>] sections with profile, dir, prompt,
                                            check, after = [...] and review = { profile = "...", max_rounds = 2 };
                                            fleet starts each task when its dependencies are done (reported
                                            done, check passed), within max_working; a review runs a reviewer
                                            of another tool family on the writer's branch and sends findings
                                            back, up to max_rounds, then blocks the task. State is kept in
                                            ~/.fleet/plans, so running it again resumes it (ADR-203)
  fleet run --status [name]                 a plan's tasks and where each stands, or every plan's
  fleet adopt [--name N] [--dir D] [--force] [--driver tmux|acp] [profile] <id | words...>
                                            resume an existing session (started outside fleet) as an agent;
                                            by ID, unique ID prefix (8+ chars) or words from fleet sessions;
                                            --driver as for spawn
  fleet sessions [--all] [--json] [-n 20] [words...]
                                            list copilot/claude sessions to adopt, newest first
  fleet queue [--json]                      the spawn queue, next to start first (ADR-269)
  fleet queue <name> <place>                move a queued agent: top, bottom, N (1 = next),
                                            before <agent> or after <agent>
  fleet ls [--json]                         the agents; DRIVER is acp or tmux, WHERE (shown once
                                            an agent runs off this machine) local or cluster:CTX
                                            (--json: an array, each agent with "schema": 1)
  fleet info [--json] <name>                one agent's facts, as fleet_info: driver (and ACP server),
                                            the fleet version that started it, status, git, session, spend
  fleet spend [--today|--since D] [--json]  what each agent has cost so far and the fleet total, read from
                                            the agents' own session files (AI credits for copilot, tokens
                                            for claude); no model is called. --today: spend per
                                            profile since midnight and the Copilot month, raw units;
                                            --since 7d: the same summed over whole days (40 at most)
  fleet burn [--tick] [--live|--dry-run] [--json] [--profile P] [--review [--out FILE]]
             [--report [--since 3d] [--out FILE]]
                                            read per-harness quotas for profiles in [burn] and plan or
                                            spawn worktree-only +burn agents before reset (dry-run by
                                            default; --tick logs to logs/burn.jsonl and publishes the
                                            report page when a burn window closes; --report publishes
                                            it by hand; --review writes the morning Accept/Reject HTML
                                            page; ADR-190, ADR-235)
  fleet schedule ls [--json] | add <route> "<calendar>" | rm <route> | run [--timer] [--force] <route>
                                            recurring routes (ADR-211): add stores a systemd calendar
                                            ("Mon 08:00") on the route and starts a fleet-sched-<route>
                                            user timer (Persistent=true) that runs schedule run --timer;
                                            a run skips on overlap and, from the timer, in quiet hours
                                            22-07, after a catch-up later than half the interval, at 2
                                            open scheduled agents or on low burn quota; every firing goes
                                            to schedule.jsonl and a skip or failure becomes an admiral
                                            open item; ls shows next and last run and its result
  fleet harness [ls [--json] | update [--dry-run] [--tick]]
                                            the agent CLIs the profiles run (and cass): version and how
                                            each was installed (npm, uv or its own updater); update runs
                                            that updater for each tool no agent or admiral on it is
                                            mid-turn, logs before/after to logs/harness.jsonl; --tick
                                            (fleet-harness.timer) tells the admiral what changed, with a
                                            rollback command (ADR-236)
  fleet stats [--since D] [--by kind|profile|model] [--json]
                                            how often fleet's own policy acted on agents (stop blocks,
                                            wakes, refused sends, done-checks, hook/screen disagreements),
                                            counted from events.jsonl; --json: an object of counts
  fleet stats --runs [--since D] [--by profile|model|effort|version|repo|week|playbook|agents_md|route|stage|arm] [--json]
                                            score closed runs from runs.jsonl: done rate with a 95%
                                            interval, done-check passes, rework, time to done, spend per
                                            done, compactions and interventions per run (ADR-170)
  fleet stats --tools [--since D] [--by tool|who|week] [--json]
                                            count the admiral's and agents' fleet tool calls from
                                            tooluse.jsonl (tool and action, never arguments), so a review
                                            sees which features get used (ADR-260)
  fleet perf [--since 14d] [--by instr|model|kind|admiral|day|week] [--json]
                                            how the admiral and the agents perform: the admiral's replies
                                            from its session logs (median and p90 words, lines, share over
                                            the 3-line budget, bullets, time from a request to its spawn)
                                            and the agents' run scorecard, grouped by the instructions hash
                                            (agents: playbook) or model, so a change shows as a new row
                                            (ADR-279)
  fleet estimate [--effort light|standard|pro] [--backtest [--last N]] [--json]
                                            wall-clock estimate (p10/p50/p90 minutes, spawn to first
                                            done) from past runs at that effort level, with median
                                            phases; --backtest scores it and the pinned table on the
                                            latest runs (ADR-208)
  fleet retro [--since 30d] [--json]
                                            trace-to-improvement report (ADR-204): runs by playbook,
                                            the running trial's control vs variant with a verdict,
                                            playbook rules whose intervention no longer fires, and
                                            recurring retro: themes; counting only, no model call
  fleet retro trial [--share 50] <patch-file> | --skill NAME | fleet retro trial --stop
                                            A/B test a playbook layer (worker.md format) on a share
                                            of new spawns, by agent name; the arm goes in the ledger.
                                            --skill: the variant works without that skill (ablation).
                                            Human only: refused inside an agent
  fleet retro promote                       write the trial's variant into ~/.fleet/worker.md, only
                                            when the verdict is not worse; human only
  fleet send [--force] [--resume] [--now|--queue] <name> ["text"]
                                            refused while the user is composing in that pane
                                            (unsubmitted text in its box; keys in the last 30 s
                                            only when the box can't be read);
                                            --force types it anyway; --resume brings back an agent
                                            closed in the last 24 h (its last session and card);
                                            text to a working ACP agent steers its running turn
                                            now (ADR-158) and says how; --queue (ACP) holds it
                                            until the turn ends; --now (ACP): cancel the running turn
                                            and send the held prompts and text at once, without text
                                            just the held ones
  fleet deck                                the decision deck (ADR-245): every open question, block and
                                            unanswered decide- page card of every agent, one card at a time;
                                            y yes (the recommended option), n no, 1-5 an option, s skip to
                                            the back, t type an answer, q quit; keys or click. The answer
                                            goes to the asking agent (else the admiral); the rest keep going
  fleet deck ls [--json]                    the cards, in deck order
  fleet deck answer <id> <y|n|1-5|option> ["text"]
  fleet deck skip <id>
  fleet deck publish                        the first 15 cards on one decide-deck page; its Send hands
                                            each answer to its agent within a minute or two
  fleet peek <name> [--raw] [-n 200]
  fleet peek --summary <name>               about 5 lines from a cheap model: what it is doing, what it
                                            waits for, any error (cached per screen; [summary] in config.toml)
  fleet peek --live <name>                  live colour view of the agent's pane, 4x a second (Space in
                                            the overview opens it in a popup; Enter puts it in ▶)
  fleet close <name> [--squad]              stop an agent and remove it from the board
                                            (--squad: a leader's agents go with it; without it they
                                            keep running and report to the admiral)
  fleet exec [--host H] -- <command...>     run a build or test for this worktree on the [exec] host:
                                            rsync the worktree (minus .git and ignored files), run it over
                                            ssh in the same subdir, pass output and exit code back; no host
                                            set: runs here
  fleet park <name>                         stop an idle agent's process to free RAM, keep it on the board
                                            as "parked" with its session id (refused while it works,
                                            waits, or sits on a prompt)
  fleet wake <name> [--force]               resume a parked agent: the same session, dir and name
                                            (--force: wake even while memory is still low)
  fleet takeover <name> [--acp]             move an idle acp agent's session into the tool's own screen
                                            (park, wake on tmux, same wall slot; Ctrl-T in its pane does
                                            it); --acp hands a tmux agent back to fleet's acp host
  fleet team ls [--json]                    teams with colour and members (running members marked)
  fleet team create <team> [colour]         new empty team; colour: a team colour of the theme (lane: purple, teal, cyan, lilac, aqua, slate) or #rrggbb
  fleet team delete <team>                  remove the team; its agents keep running
  fleet team add <team> <agent>...          add agents (moves them from another team; creates the team)
  fleet team rm <team> <agent>...           take agents out of the team
  fleet team color <team> <colour>          change the team colour
  fleet team send <team> "text"             paste into every running member
  fleet team show|hide <team>               put running members on the wall / take them off
  fleet team close <team> [--yes]           close every member (asks y/N unless --yes)
  fleet connect claude-desktop [--name ADMIRAL] [--config PATH] [--print|--dry-run] [--remove]
                                            add fleet to Claude Desktop as a pane-less admiral (default
                                            desktop, ADR-159): backs up and merges claude_desktop_config.json,
                                            keeping other servers; --print shows the result, --remove takes it out
  fleet mcp [--agent NAME] [--admiral NAME] [--rules-in-prompt]
                                            stdio MCP server: admiral tools, or the agent peer tools
                                            with --agent or when run inside an agent pane; re-execs itself
                                            in place when the fleet binary changes (--probe: self-check);
                                            --rules-in-prompt: the admiral has the rules as a system prompt file (ADR-86)
  fleet mail [--as NAME] agents | inbox [--all] [-n N] | send [--fyi|--act] <to|*> "text"
             | request <to> ["reason"] | grant <who> | deny <who> | revoke <who>
                                            message other agents (free within a team or repo, else on request); --as defaults to this pane's agent
  fleet access [ls] | log [-n N] | grant A B | deny A B | revoke A B
                                            list, read or decide agent-to-agent access
  fleet report [--as NAME] <done|blocked|question|progress> "summary"
                                            report to the admiral (for agents without MCP)
  fleet reports [--all] [--limit N] [--as NAME] [--admiral NAME] [--json]
                                            read agent reports (what fleet_reports gives the admiral):
                                            unread ones, oldest first; --all shows the last N instead.
                                            Only the admiral (a shell in no agent pane, no --as) marks
                                            them read; an agent reads the history without taking them;
                                            --json: an array of {id, from, kind, text, t}
  fleet wait [--agents a,b] [--timeout 300s] [--as NAME] [--admiral NAME]
                                            block until a new report or message arrives (an agent: its
                                            own mailbox; else the admiral's), max 10m; prints the
                                            headlines, marks nothing read. Exit 0 on news, 2 on timeout
  fleet admiral [--name N] [--json]         admiral session, context fill, generation, uptime
  fleet admiral add NAME [--profile P]      start another admiral beside main (DESIGN §6.12);
                                            --external registers one with no pane, for an MCP client (ADR-159)
  fleet admiral ls [--json]                 admirals with their agents and unread reports
  fleet admiral close NAME                  close one; its agents and unread reports go back to main
  fleet admiral min NAME                    minimize an admiral pane (main or another), or restore it
  fleet admiral give AGENT [--to NAME] [--note TEXT]
                                            hand an agent (its reports, your note) to another admiral (overview O)
  fleet admiral reset [--name N] [--handoff]         replace the admiral with a fresh session (M-R)
  fleet admiral profile [--name N] [NAME | --pick]   show the admiral's profile, or swap it (hands off; Alt-P picks)
  fleet admiral restart [--name N]          restart the admiral, resuming the same session
  fleet admiral reply [--name N]            pick an earlier admiral reply and paste it as a "> quote"
                                            into the admiral's input box, unsent (Alt-r, ADR-189)
                                            ("fleet supervisor ..." still works: deprecated alias)
  fleet note [--agent NAME] [--admiral N] [--pin [--topic ROUTE] [--until DATE]] [--open KIND [--ctx C]] "text"  append a note to ~/.fleet/decisions.log; --pin keeps it in every brief (--topic: with that route instead; --until: archived after DATE); --open promise|ask|request also files it as an open item (ADR-164)
  fleet note --done ID ["outcome"]  close an open item and log it
  fleet note --archived | --restore ID  list the archived (stale or superseded) open items, or open one again (ADR-241)
  fleet playbook [--effort LEVEL] [--profile NAME] [dir]
                                            print the worker playbook prepended to a spawn prompt in dir
                                            (built-in + ~/.fleet/worker.md + the repo's .fleet/worker.md;
                                            --effort light|standard|pro, default pro; --profile adds that
                                            profile's tool guide and prompt_note)
  fleet rule add|ls|rm [--repo DIR] [--json] ["text" | N]
                                            standing rules every new spawn's playbook carries: bullets in
                                            ~/.fleet/worker.md, or with --repo the repo's .fleet/worker.md
  fleet touching [-C dir] [--json] [--all] [--graph] [file...]
                                            files other worktrees of this repo change; with files, only
                                            the overlaps (exit 0 none, 1 overlap, 2 error). Agents'
                                            uncommitted result files don't count; worktrees whose work
                                            is already in main are left out unless --all. With files
                                            and a fresh code graph (or --graph) it also lists worktrees
                                            changing code one call or reference away and which branch
                                            merges first; --graph=false turns that off. --graph with no
                                            files checks this worktree's changes. Exit stays the overlap
                                            answer. A file both sides have committed that git merge-tree
                                            merges without a conflict is marked "merges clean" and is
                                            no overlap; so is an append-only doc
  fleet graph [-C dir] [--force] [--path] [--json]
                                            build or refresh the repo's code graph (graphify, optional)
                                            under ~/.fleet/graphs; --path prints its directory for
                                            GRAPHIFY_OUT. Agents get it automatically; rebuilt after
                                            fleet merge unless [integrations.graphify] build = "manual"
  fleet worktrees [--repo DIR] [--json] [--prune [--min-age DUR]]
                                            the repo's leftover worktrees under <repo>.wt/: size, merged,
                                            dirty, and which agent holds each (merged: in main by ancestry
                                            or equal patch). --prune removes the merged, clean ones no
                                            live or parked agent holds, copying untracked result files to
                                            ~/.fleet/results/<repo>/<worktree>/ first (git's own refusal
                                            guards other uncommitted work; never --force)
  fleet checkpoints [--json] <agent>      the agent's turn checkpoints, newest first: its worktree
                                            (uncommitted and untracked files too) saved when a turn
                                            ends, on refs/fleet/ckpt/<agent>/<n>; the last 20 are kept
  fleet rollback [--force] <agent> [n]      put the agent's worktree back to checkpoint n (default: the
                                            one before now). Saves the current state first and prints
                                            the rollback that undoes it; HEAD stays. Refused while the
                                            agent is working unless --force
  fleet branches [--repo DIR] [--json] [--prune]
                                            the repo's fleet/ branches on origin, merged or not, and the
                                            agent on each. --prune deletes the merged ones (by ancestry or
                                            equal patch) no live, parked or recently closed agent is on
  fleet config explain [--json] [profile]   the settings a spawn of profile gets (default: [defaults]
                                            profile, else claude-copilot), each with the layer that set it: --driver,
                                            [profile.<name>], [defaults], the tool profile or built-in;
                                            and the FLEET_* variables set here
  fleet adr claim [--for AGENT] [-C dir]    take the next free ADR number (DESIGN.md §14, or [adr] in
                                            .fleet/repo.toml) and print it;
                                            atomic, so parallel agents never pick the same one
  fleet adr claim --take N [--for AGENT]    take over ADR N when it is claimed for you or by your lead
                                            (squad leader or admiral), so fleet merge accepts it; refused,
                                            naming the holder, when anyone else has it
  fleet adr ls [--json] [-C dir]            ADR numbers claimed but not yet on main
  fleet adr release <N> [-C dir]            give a number back (a claim also frees itself once its ADR is on main)
  fleet design [-C dir] <ADR-N | §x | words>
                                            print one ADR or section of the nearest DESIGN.md
                                            (words match headings and ADR titles); read that,
                                            never the whole file
  fleet page check <brief.json>             lint a page brief against the executive page format (ADR-197):
                                            answer first, short text, cited sources, decision cards
  fleet page render <brief.json> <dir>      write the page (index.html, and answer.json when it asks)
  fleet page publish [--replace] <brief.json>
                                            check, render and publish it with the artifact CLI; prints
                                            the URL. Submit sends the answers back (artifact answer)
  fleet merge [-C dir] [--dry-run [--json]] [--check CMD] [--retries N]
                                            rebase this worktree's branch onto main, run the checks,
                                            merge into the local main checkout and run them again.
                                            Conflicts in the append-only docs keep both sides in the
                                            file's order; any other conflict aborts the rebase and
                                            exits 1, naming the files and the other worktree.
                                            Stops first if the branch's new ADR number is on main or
                                            another agent's claim: renumber via fleet adr claim, or
                                            fleet adr claim --take N when your lead claimed it for you.
                                            The check and the docs come from .fleet/repo.toml, else
                                            make build && go vet, CHANGELOG.md and DESIGN.md.
                                            --dry-run prints the order it would take, with the files
                                            git merge-tree says really conflict; an overlap that merges
                                            clean sets no order. Never pushes,
                                            never removes the worktree
  fleet merge --queue [--dry-run [--json]] [--check CMD] [branch...]
                                            land the named or all ready branches (pushed, CI green
                                            on the head) in one batch: rebase them onto main in a
                                            scratch worktree, check once, fast-forward local main;
                                            a red batch is bisected to the failing branch, which is
                                            reported with its output while the rest land (ADR-206)
  fleet merge --handoff AGENT               one CI poll of the branch AGENT handed over with its
                                            done report: merge on green, send red back (ADR-267;
                                            fleet runs it once a minute)
  fleet profiles                            list tool profiles (~/.fleet/tools.toml)
  fleet profiles registry [--json]          list the ACP registry's agents (FLEET_ACP_REGISTRY overrides its URL)
  fleet profiles registry add [--as NAME] <id>
                                            append a profile for that agent to ~/.fleet/tools.toml: its ACP
                                            server under the acp driver; never installs it (ADR-255)
  fleet kagent acp [--context CTX] [--agent NS/NAME] [--url URL]
                                            ACP adapter of the kagent profile: an agent in a Kubernetes
                                            cluster over kagent's A2A gateway (ADR-145)
  fleet models [--json] [profile...]        which profiles can select a model and their defaults; with a
                                            profile, the models its tool offers (asked over ACP, no tokens)
  fleet snap [-C dir] [--set NAME] [--socket S] <agent | pane-id> <state>
                                            save the agent's pane as a status fixture in
                                            internal/status/testdata/<tool>/<state>.txt, so the table test
                                            picks it up; state is working, waiting, idle, error or stuck
                                            (optionally <state>-<variant>). A tmux pane id needs --set, and
                                            --socket (fleet-test-*) to read a scratch tmux server
  fleet wall <apply|refresh|preset N|show NAME|emphasis>   wall control (used by tmux key bindings)
  fleet wall <add NAME|next|prev|untarget>  add a pane, next/previous waiting agent into the ▶ pane, clear ▶
  fleet wall <undo|pin NAME>                undo the last ▶ replace (again: redo); pin/unpin a pane
  fleet wall <hide-all|restore|toggle-all>  take every agent pane off the wall (agents keep running),
                                            put them back, or whichever fits (Alt-X)
                                            (--keep-focus: show/add leave keyboard focus where it is;
                                            --notify: the result goes to a tmux message, not stdout)
  fleet present [on|off]                    presenting: while on, or while a screen share or call is detected,
                                            agents can't open the browser; blocked URLs are listed here after
  fleet keys [--markdown]                   list every hotkey (Alt-? in tmux, ? in the overview)
  fleet recall [--days N] [-n 10] [--refresh] [--json] <words...>
                                            what was I doing on X: agent reports and notes, and every
                                            Copilot CLI and Claude Code session through cass when it is
                                            installed (local only; --refresh updates its index first)
  fleet trix [-C dir] [-n 3] [--json] <task words...>
                                            bag-o-trix: the 3 best tricks we already proved (ADRs, ingests,
                                            skills, playbook) for a task; show <id> | ls [--tag T] | refresh |
                                            set <id> <field> <value> | page [-o f.html] [--publish] (ADR-240) |
                                            add --proven <where> <name> <how>: record one you proved (ADR-262)
  fleet day [--since 24h|3d|DATE]           token-free digest: what waits on you, what got done by area,
                                            what is on the board, sessions run outside fleet
  fleet away [NAME] [--json]                while you were away: Landed, Waits on you, Next per agent since
                                            you last focused its pane, and its thread in builds with threads
                                            (a focus shows it too; ADR-246, ADR-270)
  fleet burst [start|status|stop|last]      a focus burst with no fixed length (Flowtime, ADR-248): start
                                            counts up in the overview header; stop prints what landed, what
                                            was answered and who was spawned, from fleet's records; last
                                            prints the last one. The watcher starts and stops bursts from
                                            your activity by itself (ADR-271)
  fleet capture [--admiral NAME] ["text"]   tell the admiral from anywhere (ADR-250): no text opens a one-line
                                            prompt (fuzzel, rofi, wofi, zenity or kdialog); bind it to a desktop
                                            hotkey (docs/keys.md). Logged to ~/.fleet/capture.log first
  fleet tips [--json] | hide <id|current> | unhide <id>
                                            every feature tip, grouped (ADR-259); one shows on the status line
                                            when it helps, a click on it or hide stops it; [tips] enabled = false
  fleet sidepane [ls] | open|close|toggle <name>
                                            a live read-only view beside the admiral as a pinned wall tile
                                            (ADR-261): board (the agents by status), or a view an extension
                                            adds; ls lists them; [sidepanes.<name>] every, filter
  fleet changes [--json]                    what's new in fleet: its latest features, newest first (Alt-g)
  fleet version                             the release tag and commit this binary was built from
  fleet logo [--no-anim]                    play the start-up banner again (ADR-171)
  fleet theme [<name|number>]               list the colour themes, numbered (* = in use), or set one in
                                            config.toml; a running fleet redraws in a few seconds (ADR-201)
  fleet theme preview [file.html]           one HTML page with every theme on a mock wall, by number
  fleet update [--check | --now]            auto-upgrade state of a release install; --check asks GitHub for
                                            the latest release, --now installs it at once (ADR-114)
  fleet doctor [--json]                     pre-flight check: tmux version, UTF-8 locale, ~/.local/bin on
                                            PATH, config.toml and tools.toml parse, and the command of the
                                            admiral's profile and of each profile you define is found.
                                            One line per check (ok, warn, fail + fix); exit 1 on a fail
  fleet watch [--interval 1s] [--tick 200ms]
                                            run the status watcher in the foreground: it keeps the board,
                                            the pane border titles, fleet ls and the overview agreeing even
                                            with no window open. fleet up starts one in the background;
                                            it re-execs itself when bin/fleet is rebuilt
  fleet watch --once | --stop | --probe     refresh every status once / stop the running watcher / print ok
  fleet web [--listen ADDR] [--allow-host NAME,...]
                                            browser view of the fleet: live tiles, an agent's screen,
                                            answer its prompt, send a line or allowed keys (refused while
                                            you type in that pane). Listens on 127.0.0.1:7777
                                            ($FLEET_WEB_LISTEN); prints a URL with the token, kept in
                                            ~/.fleet/web.json ($FLEET_WEB_TOKEN overrides). A proxy sends
                                            "Authorization: Bearer <token>"; --allow-host ($FLEET_WEB_HOSTS)
                                            names the host the browser uses through it
  fleet hook <event> [--agent NAME] [--waiting-for TEXT]
                                            record what a tool's own hook just said (stop, notification,
                                            pretooluse, …) in ~/.fleet/status/<name>.json; fleet wires this
                                            into Claude per agent at spawn, never into your own settings

local preferences (never committed): ~/.config/fleet/config.toml ($FLEET_CONFIG overrides)
  sets the starting mode (mode = "auto": no permission prompts, any tool),
  extra args, prompt auto-submit,
  the worker playbook (playbook = false turns it off) and the per-agent git
  worktree (worktree = false turns it off);
  [defaults] max_working and the [memory] RAM guard (guard, min_free, check_every)
  are re-read live, so a change takes effect without restarting fleet;
  [defaults] theme picks the TUI palette: lane (default), catppuccin,
  stealth, neon-drive, phosphor, graphite, eight vivid ones (mocha-vivid,
  aura, eldritch, cyberdream, moonfly, poimandres, horizon, ultraviolet),
  fifteen neon ones (laserwave, fairy-floss, vaporwave, tokyo-night-storm,
  rose-pine-moon, moonlight, spaceduck, challenger-deep, fluoromachine,
  synthwave-glow, neon-acid, cyberpunk, outrun, hotline, bubblegum) or
  one of 20 VS Code themes (shades-of-purple, dracula, ...; see THEMES.md) --
  set it with fleet theme <name>, or press T in the overview to preview and
  save one;
  [defaults] animation = false keeps the start-up banner and the header
  logo still (both also off under NO_COLOR and FLEET_NO_ANIM; the banner also
  in CI, outside a terminal and inside tmux);
  see examples/config.toml.example`

// openFleet is fleet.Open; tests point it at a throwaway socket.
var openFleet = fleet.Open

func run(args []string) error {
	args, err := topLevelProfile(args)
	if err != nil {
		return err
	}
	// fleet theme is how a bad [defaults] theme gets fixed, so it runs on
	// the default palette instead of stopping.
	if err := loadTheme(); err != nil && (len(args) == 0 || args[0] != "theme") {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	cmd, rest := args[0], args[1:]
	if cmd != "away" || !slices.Contains(rest, "--seen") { // the pane-focus hook, not the user
		noteUse(commandName(cmd))
	}
	if cmd == "fakeagent" {
		if code := fake.Main(rest, os.Stdin, os.Stdout, os.Stderr); code != 0 {
			os.Exit(code)
		}
		return nil
	}
	if h := statelessCmds[cmd]; h != nil {
		return h(rest)
	}
	if h := extCmds[cmd]; h != nil {
		return h(rest)
	}
	if cmd == "changes" {
		return cmdChanges(rest)
	}
	f, err := openFleet()
	if err != nil {
		return err
	}
	name := commandName(cmd)
	if err := leaderScope(f, name, rest); err != nil {
		return err
	}
	if err := extBefore(f.Home, name); err != nil {
		return err
	}
	if name == "admiral" { // also "supervisor", the deprecated alias (ADR-26)
		return cmdAdmiral(f, cmd, rest)
	}
	if h := fleetCmds[name]; h != nil {
		return h(f, rest)
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

// statelessCmds need no fleet state or tmux; run tries them before it opens
// the fleet.
var statelessCmds = map[string]func(args []string) error{
	"keys":      cmdKeys,
	"playbook":  cmdPlaybook,
	"rule":      cmdRule,
	"touching":  cmdTouching,
	"exec":      cmdExec,
	"adr":       cmdADR,
	"design":    cmdDesign,
	"page":      cmdPage,
	"stats":     cmdStats,
	"estimate":  cmdEstimate,
	"retro":     cmdRetro,
	"merge":     cmdMerge,
	"graph":     cmdGraph,
	"acp-host":  cmdACPHost,
	"kagent":    cmdKagent,
	"version":   cmdVersion,
	"--version": cmdVersion,
	"logo":      cmdLogo,
	"theme":     cmdTheme,
	"doctor":    cmdDoctor,
	"present":   cmdPresent,
	// clip-clean is run by tmux's copy-command on each selection (ADR-28).
	"clip-clean": cmdClipClean,
	// browser-guard is run by the browser shims on an agent's PATH (ADR-200).
	"browser-guard": cmdBrowserGuard,
}

// fleetCmds run on an open fleet, keyed by commandName.
var fleetCmds = map[string]func(f *fleet.Fleet, args []string) error{
	"spawn":      cmdSpawn,
	"run":        cmdRun,
	"recall":     cmdRecall,
	"perf":       cmdPerf,
	"trix":       cmdTrix,
	"bag-o-trix": cmdTrix,
	"day":        cmdDay,
	"away":       cmdAway,
	"burst":      cmdBurst,
	"capture":    cmdCapture,
	"adopt":      cmdAdopt,
	"sessions":   cmdSessions,
	"ls":         cmdLs,
	"queue":      cmdQueue,
	"spend":      cmdSpend,
	"burn":       cmdBurn,
	"schedule":   cmdSchedule,
	"harness":    cmdHarness,
	"worktrees":  cmdWorktrees,
	"branches":   cmdBranches,
	"info":       cmdInfo,
	"send":       cmdSend,
	"deck":       cmdDeck,
	"peek":       cmdPeek,
	"close":      cmdClose,
	"kill":       cmdClose, // hidden alias
	"park":       cmdPark,
	"wake":       cmdWake,
	"takeover":   cmdTakeover,
	"team":       cmdTeam,
	"mcp":        cmdMCP,
	"connect":    cmdConnect,
	"mail":       cmdMail,
	"access":     cmdAccess,
	"report":     cmdReport,
	"reports":    cmdReports,
	"wait":       cmdWait,
	"models":     cmdModels,
	"config":     cmdConfig,
	"profiles":   cmdProfiles,
	"note":       cmdNote,
	"ui":         func(f *fleet.Fleet, _ []string) error { return cmdUI(f) },
	"up":         cmdUp,
	"wall":       cmdWall,
	"snap":       cmdSnap,
	"watch":      cmdWatch,
	"update":     cmdUpdate,
	"hook":       cmdHook,
	"web":        cmdWeb,
	"help":       cmdHelp,
	"-h":         cmdHelp,
	"--help":     cmdHelp,
}

func cmdHelp(*fleet.Fleet, []string) error {
	fmt.Println(usage)
	return nil
}

func cmdInfo(f *fleet.Fleet, rest []string) error {
	asJSON := len(rest) > 0 && rest[0] == "--json"
	if asJSON {
		rest = rest[1:]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet info [--json] <name>")
	}
	out, err := f.Info(rest[0])
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(os.Stdout, infoFields(out))
	}
	fmt.Println(out)
	return nil
}

// infoKey matches the start of one fleet info field; any other line (the
// queue's indented items) continues the field before it.
var infoKey = regexp.MustCompile(`^[a-z][a-z0-9 _-]*:`)

// infoFields turns fleet info's "key: value" lines into an object, the key
// in snake case ("git ahead of main" -> git_ahead_of_main).
func infoFields(out string) map[string]string {
	m := map[string]string{}
	last := ""
	for line := range strings.SplitSeq(out, "\n") {
		if !infoKey.MatchString(line) {
			if last != "" {
				m[last] += "\n" + line
			}
			continue
		}
		k, v, _ := strings.Cut(line, ":")
		last = strings.ReplaceAll(k, " ", "_")
		m[last] = strings.TrimSpace(v)
	}
	return m
}

// printJSON writes v indented, the shape every --json flag prints.
func printJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	return nil
}

func cmdSend(f *fleet.Fleet, rest []string) error {
	flags := map[string]bool{}
	for len(rest) > 0 && slices.Contains([]string{"--force", "--resume", "--now", "--queue"}, rest[0]) {
		flags[rest[0]] = true
		rest = rest[1:]
	}
	force, resume, now, queue := flags["--force"], flags["--resume"], flags["--now"], flags["--queue"]
	if now && len(rest) == 1 && !queue { // flush the held prompts only
		return f.SendNow(rest[0], "")
	}
	if len(rest) < 2 || (now && queue) {
		return fmt.Errorf("%s", sendUsage)
	}
	text := strings.Join(rest[1:], " ")
	if err := f.ClosedError(rest[0], "use fleet send --resume"); err != nil {
		if !resume {
			return err
		}
		_, held, err := f.Resume(rest[0], text)
		if err != nil {
			return err
		}
		if held {
			fmt.Println("resumed " + rest[0] + ": " + fleet.HeldNote(rest[0]))
		}
		return nil
	}
	if r, code := f.SendBlock(rest[0], true); r != "" && !force {
		f.Intervene(rest[0], board.KindSendRefused, code)
		return fmt.Errorf("not sent: %s; fleet send --force types it anyway", r)
	}
	d, err := f.Deliver(rest[0], text, now, queue)
	if err != nil || now {
		return err
	}
	fmt.Println(fleet.DeliveryNote(rest[0], d))
	return nil
}

const sendUsage = `usage: fleet send [--force] [--resume] [--now|--queue] <name> "text"`

func cmdClose(f *fleet.Fleet, rest []string) error {
	squad := false
	if n := len(rest); n > 0 && rest[n-1] == "--squad" {
		squad, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet close <name> [--squad]")
	}
	if squad {
		bad := 0
		for _, r := range f.SquadCloseAll(rest[0]) {
			if r.OK {
				n := ""
				if r.Note != "" {
					n = ". " + r.Note
				}
				fmt.Println("closed " + r.Agent + n)
				continue
			}
			bad++
			fmt.Fprintln(os.Stderr, r.Agent+": "+r.Note)
		}
		if bad > 0 {
			return fmt.Errorf("%d squad agent(s) not closed", bad)
		}
	} else if note := fleet.SquadNote(rest[0], f.Squad(rest[0])); note != "" {
		fmt.Println(note)
	}
	return f.Close(rest[0])
}

func cmdPark(f *fleet.Fleet, rest []string) error {
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet park <name>")
	}
	if err := f.Park(rest[0], ""); err != nil {
		return err
	}
	fmt.Printf("parked %s · fleet wake %s resumes it\n", rest[0], rest[0])
	return nil
}

func cmdWake(f *fleet.Fleet, rest []string) error {
	force := false
	if n := len(rest); n > 0 && rest[n-1] == "--force" {
		force, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet wake <name> [--force]")
	}
	ag, err := f.Wake(rest[0], force)
	if err != nil {
		return err
	}
	fmt.Printf("woke %s (%s) session %s in %s pane %s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID)
	return nil
}

func cmdProfiles(f *fleet.Fleet, args []string) error {
	if len(args) > 0 && args[0] == "registry" {
		return cmdProfilesRegistry(f, args[1:])
	}
	for _, n := range tools.Names(f.Profiles) {
		p := f.Profiles[n]
		argv, _ := p.Argv(tools.Vars{Fleet: "fleet", Name: "<name>", ID: "<id>", PeerMCP: "<peer-mcp>", PeerMCPClaude: "<peer-mcp>"}, tools.Launch{})
		fmt.Printf("%-16s %s  (patterns=%s can=%s)\n", n, strings.Join(argv, " "), p.Patterns, strings.Join(p.Caps(), ","))
	}
	fmt.Printf("\nprofiles: built-in + %s + [profile.*] in %s\n", tools.Path(f.Home), prefs.Path())
	return nil
}

func cmdSpawn(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
	isFake := fs.Bool("fake", false, "use the fake agent profile")
	wt := fs.Bool("worktree", false, "give the agent its own git worktree, whatever config.toml says")
	noWT := fs.Bool("no-worktree", false, "spawn straight into dir, with no worktree of its own")
	goal := fs.String("goal", "", "task card: the goal in one line")
	check := fs.String("check", "", "task card: done-check command, run in the agent's dir when it reports done (default: done_check, else merge_check, in the repo's .fleet/repo.toml; \"none\" for no check)")
	checkExit := fs.Int("check-exit", 0, "task card: exit code the done-check must return")
	result := fs.String("result", "", "task card: result file the agent writes, relative to its dir (default "+fleet.DefaultResult+", or result-<name>.md without a worktree of its own; result.md given explicitly is renamed the same way)")
	leader := fs.Bool("leader", false, "make it a leader: it may spawn a squad of its own and its agents report to it")
	interactive := fs.Bool("interactive", false, "the user talks to it directly: never auto-closed, reports progress until the user ends the session")
	effort := fs.String("effort", "", "worker playbook level: light, standard or pro (default: pro with a worktree, light without)")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default: driver in config.toml, else tmux)")
	model := fs.String("model", "", "model the agent runs: any id the profile's tool offers (fleet models <profile>; default: the profile's)")
	owner := fs.String("admiral", "", "admiral that owns the agent and gets its reports (default main)")
	first := fs.Bool("first", false, "if it has to queue, queue it at the top (--position top)")
	position := fs.String("position", "", "its place if it has to queue: "+fleet.QueuePlaces)
	route := fs.String("route", "", "fill dir, profile, effort, model, check, worktree, may, interactive and the prompt template from this route in routes.toml (flags win); args are then <name> [\"task\"]")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *owner != "" && *owner != supervisor.Main && !supervisor.Exists(f.Home, *owner) {
		return fmt.Errorf("no admiral %q (fleet admiral ls)", *owner)
	}
	var o fleet.SpawnOpts
	o.Role = fleet.Role{Leader: *leader, Interactive: *interactive, Admiral: *owner}
	o.Effort = *effort
	o.Driver = *driver
	o.Model = *model
	o.Place = *position
	if *first && o.Place == "" {
		o.Place = "top"
	}
	o.Card = fleet.NormalizeCard(&board.Card{Goal: *goal, Check: *check, Want: *checkExit, Result: *result})
	var set []string
	var interactiveSet *bool
	// Read which flag was passed, not just its value, so --worktree=false and
	// --no-worktree=false mean what they say.
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "worktree":
			set, o.Worktree = append(set, fl.Name), wt
		case "no-worktree":
			v := !*noWT
			set, o.Worktree = append(set, fl.Name), &v
		case "interactive":
			interactiveSet = interactive
		}
	})
	if len(set) > 1 {
		return fmt.Errorf("--worktree and --no-worktree are opposites; pass one")
	}
	a := fs.Args()
	var name, profile, dir, prompt string
	if *route != "" {
		if *isFake {
			return fmt.Errorf("--route and --fake don't mix: the route names the profile")
		}
		var err error
		if name, profile, dir, prompt, err = spawnRoute(f, *route, a, &o, interactiveSet); err != nil {
			return err
		}
	} else if *isFake {
		if len(a) < 1 {
			return fmt.Errorf("usage: fleet spawn --fake <name> [dir]")
		}
		name, profile = a[0], "fake"
		if len(a) > 1 {
			dir = a[1]
		}
	} else {
		if len(a) < 2 {
			return fmt.Errorf("usage: fleet spawn <name> <profile> [dir] [\"prompt\"]")
		}
		name, profile = a[0], a[1]
		if len(a) > 2 {
			dir = a[2]
		}
		if len(a) > 3 {
			prompt = strings.Join(a[3:], " ")
		}
	}
	// A leader that reaches for the CLI instead of fleet_squad_spawn used to
	// get a sibling: not in its squad, not in its team, reporting to the
	// admiral. Give it the squad member it meant (ADR-58).
	spawn := f.SpawnWith
	squadNote := ""
	me := f.Whoami("")
	if a, ok := f.Store.Load().Agents[me]; ok && me != "" && a.LeadBy != "" && *leader {
		// A top-level leader started from inside a squad would step
		// around max_depth (ADR-59).
		return fmt.Errorf("you are in %s's squad; your agents may not lead squads. Report to your leader instead", a.LeadBy)
	}
	if me != "" && f.IsLeader(me) {
		if *leader {
			return fmt.Errorf("you lead a squad; your agents may not lead squads of their own. Spawn with the fleet_squad_spawn tool")
		}
		spawn = func(o fleet.SpawnOpts, name, profile, dir, prompt string) (*board.Agent, error) {
			return f.SquadSpawn(me, o, name, profile, dir, prompt)
		}
		squadNote = "in your squad: it reports to you, not to the admiral. Spawn with the fleet_squad_spawn tool, not the CLI\n"
	}
	ag, err := spawn(o, name, profile, dir, prompt)
	if err != nil {
		return err
	}
	if ag.Status == string(status.Queued) {
		sp := f.Spot(ag.Name)
		fmt.Printf("queued %s (%s): %d ahead of it, %d busy, %s %d\n", ag.Name, f.SpawnLabel(ag), sp.Ahead, sp.Busy, sp.Key, sp.Limit)
		if ag.LastLine != "" {
			fmt.Println(ag.LastLine)
		}
		return nil
	}
	fmt.Printf("spawned %s (%s) in %s pane %s%s\n", ag.Name, f.SpawnLabel(ag), ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	fmt.Print(squadNote)
	if w := ag.Worktree; w != nil {
		fmt.Printf("worktree %s on branch %s (of %s)\n", w.Path, w.Branch, w.Repo)
	}
	if ag.Leader {
		fmt.Printf("leader: it has squad tools, and its agents' reports go to it\n")
	}
	if c := ag.Card; c != nil {
		fmt.Printf("task card: result file %s\n", c.Result)
		if c.Check != "" {
			fmt.Printf("done-check on report done: %s (want exit %d)\n", c.Check, c.Want)
		}
	}
	return nil
}

// leaderScope keeps the CLI run from inside a leader's pane to that
// leader's own squad, the same scope its fleet_squad_* tools have: it may
// close, send to, park and wake its members and nobody else, and it may not
// type into a member's prompt (ADR-53, ADR-59). Outside an agent pane, or
// in a plain agent's, nothing changes.
func leaderScope(f *fleet.Fleet, cmd string, rest []string) error {
	switch cmd {
	case "close", "kill", "send", "park", "wake", "takeover":
	default:
		return nil
	}
	me := f.Whoami("")
	if me == "" || !f.IsLeader(me) {
		return nil
	}
	// The target is the first non-flag argument: none of these commands
	// has a flag that takes a value. One that does must be skipped here.
	target := ""
	for _, a := range rest {
		if !strings.HasPrefix(a, "-") {
			target = a
			break
		}
	}
	if target == "" {
		return nil // the command's own usage error says what is missing
	}
	m, err := f.SquadMember(me, target)
	if err != nil {
		return fmt.Errorf("you lead a squad, so fleet %s acts only on your own agents: %w", cmd, err)
	}
	if cmd == "send" && m.Status == string(status.Waiting) {
		return fmt.Errorf("%s is on a prompt; report it to the admiral, you may not answer prompts", target)
	}
	return nil
}

func cmdAdopt(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	name := fs.String("name", "", "agent name (default: base name of dir)")
	dir := fs.String("dir", "", "working dir (default: the session's)")
	force := fs.Bool("force", false, "skip the session-exists and in-use checks")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default as for spawn)")
	a, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(a) == 0 {
		return fmt.Errorf("usage: fleet adopt [--name N] [--dir D] [--force] [--driver tmux|acp] [profile] <id | words...>")
	}
	ag, err := f.AdoptArgs(fleet.AdoptOpts{Name: *name, Dir: *dir, Force: *force, Driver: *driver}, a)
	if err != nil {
		return err
	}
	fmt.Printf("adopted %s (%s) session %s in %s pane %s%s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	return nil
}

func cmdSessions(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	all := fs.Bool("all", false, "include sessions with no prompt and ones on the board")
	asJSON := fs.Bool("json", false, "JSON output")
	n := fs.Int("n", 20, "max sessions (0 = all)")
	words, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	ss, err := f.Sessions(sessions.Opts{Words: words, All: *all, Limit: *n})
	if err != nil {
		return err
	}
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		if ss == nil {
			ss = []sessions.Session{}
		}
		return e.Encode(ss)
	}
	home, _ := os.UserHomeDir()
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "AGE\tPROFILE\tDIR\tTITLE\tID\tFLAGS")
	for _, s := range ss {
		d := s.Dir
		if home != "" && (d == home || strings.HasPrefix(d, home+"/")) {
			d = "~" + d[len(home):]
		}
		if r := []rune(d); len(r) > 40 {
			d = "…" + string(r[len(r)-39:])
		}
		var flags []string
		if s.InUse {
			flags = append(flags, "in use")
		}
		if s.OnBoard {
			flags = append(flags, "on board")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", sessions.Age(time.Since(s.Updated)), s.Profile, d, sessions.OneLine(s.Title, 60), sessions.Short(s.ID), strings.Join(flags, ", "))
	}
	return w.Flush()
}

// parseInterleaved parses flags that may come before, between or after positionals.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

func cmdLs(f *fleet.Fleet, args []string) error {
	// `fleet ls` drains the queue and runs the memory guard too, so neither
	// waits for the overview TUI (§7, §7a). The launch runs in this
	// process: a goroutine would die with it.
	f.DrainQueue, f.DrainSync = true, true
	as, err := f.Refresh()
	if err != nil {
		return err
	}
	return writeLs(os.Stdout, as, f.Teams.ByAgent(), len(args) > 0 && args[0] == "--json")
}

// lsAgent adds the schema and team fields to the JSON of an agent without
// touching board.Agent. `fleet ls --json` stays a bare array, which scripts
// already parse, so the schema number (ADR-126) rides on each element.
type lsAgent struct {
	*board.Agent
	Team      string `json:"team,omitempty"`
	TeamColor string `json:"team_color,omitempty"`
}

// MarshalJSON splices the extra fields onto the agent's own JSON. board.Agent
// marshals itself (ADR-58), and an embedded type's marshaller would otherwise
// be promoted and swallow them.
func (l lsAgent) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(l.Agent)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return b, nil
	}
	var extra []byte
	where := ""
	if l.Where == "" {
		where = l.WhereName() // "local"; a remote agent's own "where" is already in b (ADR-150)
	}
	for _, kv := range [][2]string{{"team", l.Team}, {"team_color", l.TeamColor}, {"where", where}} {
		if kv[1] == "" {
			continue
		}
		v, err := json.Marshal(kv[1])
		if err != nil {
			return nil, err
		}
		extra = append(append(extra, `,"`+kv[0]+`":`...), v...)
	}
	out := fmt.Appendf(nil, `{"schema":%d`, board.Schema)
	if len(b) > 2 {
		out = append(append(out, ','), b[1:len(b)-1]...)
	}
	return append(append(out, extra...), '}'), nil
}

// writeLs prints the agent table. The TEAM column appears only when a listed
// agent has a team, so the output without teams is unchanged.
func writeLs(out io.Writer, as []*board.Agent, teams map[string]team.Info, asJSON bool) error {
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		ls := make([]lsAgent, len(as))
		for i, a := range as {
			ls[i] = lsAgent{Agent: a, Team: teams[a.Name].Team, TeamColor: teams[a.Name].Color}
		}
		return e.Encode(ls)
	}
	withTeam, withWhere := false, false
	for _, a := range as {
		if teams[a.Name].Team != "" {
			withTeam = true
		}
		if a.Where != "" {
			withWhere = true
		}
	}
	where := func(a *board.Agent) string { return "" }
	if withWhere {
		where = func(a *board.Agent) string { return "\t" + a.WhereName() }
	}
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	if withTeam {
		fmt.Fprint(w, "NAME\tTEAM\tPROFILE\tDRIVER")
	} else {
		fmt.Fprint(w, "NAME\tPROFILE\tDRIVER")
	}
	if withWhere {
		fmt.Fprint(w, "\tWHERE")
	}
	fmt.Fprintln(w, "\tSTATUS\tFOR\tPANE\tLAST LINE")
	colors := []string{""}
	for _, a := range as {
		ll := a.LastLine
		if len(ll) > 60 {
			ll = ll[:60]
		}
		name := a.Name
		if withTeam {
			ti := teams[a.Name]
			cell := ""
			if ti.Team != "" {
				cell = teamMark + " " + ti.Team
			}
			name += "\t" + cell
			colors = append(colors, ti.Color)
		}
		fmt.Fprintf(w, "%s\t%s\t%s%s\t%s\t%s\t%s\t%s\n", name, a.Profile, a.DriverName(), where(a), a.Status, time.Since(a.StatusSince).Round(time.Second), a.PaneID, ll)
	}
	w.Flush()
	table := buf.String()
	if withTeam {
		table = colourMarks(table, strings.Index(table, "TEAM"), colors)
	}
	return printColoured(out, table)
}

func cmdPeek(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("peek", flag.ContinueOnError)
	fs.Bool("raw", true, "raw pane text (summaries come in slice 7)")
	n := fs.Int("n", 0, "lines of history")
	live := fs.Bool("live", false, "live colour view of the pane (the preview popup)")
	sum := fs.Bool("summary", false, "about 5 lines from a cheap model instead of the pane text")
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if name == "" && fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	if name == "" {
		return fmt.Errorf("usage: fleet peek <name> [--raw] [-n N] | fleet peek --live <name> | fleet peek --summary <name>")
	}
	if *live {
		return cmdPeekLive(f, name)
	}
	if *sum {
		return cmdPeekSummary(f, name)
	}
	out, err := f.Peek(name, *n)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

// dirNote tells the user when fleet did not start the agent where it was
// asked to: a home-directory spawn goes to a scratch dir of its own (ADR-47).
func dirNote(f *fleet.Fleet, dir string) string {
	if !f.InScratch(dir) {
		return ""
	}
	return "\n  " + fleet.RedirectNote()
}

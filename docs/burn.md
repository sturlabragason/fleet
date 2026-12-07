# Quota Burn (`fleet burn`)

`fleet burn` uses leftover subscription quota before a rolling or weekly reset by spawning worktree-only agents for pending backlog items tagged `+burn` (ADR-190).

Phase 1 runs in **dry-run mode by default**: it reads quotas, computes how many runs fit above the reserve, selects candidate `+burn` tasks, and logs what it would do without spawning or messaging any agent.

## How it works

On each tick (`fleet burn --tick`), fleet refreshes the board as `fleet ls` does, then for every profile listed in `[burn] profiles`:

1. **Read quota** using the profile's reader:
   - `agy`: runs `agy -p /quota` (no model call) and parses every weekly and 5-hour window.
   - `nanogpt` (for `pi`): calls the NanoGPT subscription usage API (`https://nano-gpt.com/api/subscription/v1/usage`, or a management endpoint via `usage_url` + `token_env`).
   - `ai-usagebar` (for `claude` profiles): runs `ai-usagebar usage --json` through the companion contract and reads the entry `anthropic@<account>`. Each Claude seat is one `[[anthropic.accounts]]` entry in `~/.config/ai-usagebar/config.toml` whose `label` is the `account` set in `[burn.<profile>]`; an `Extra usage` metric counts as overage.
2. **Safety gates**:
   - Skips profiles whose reader reports paid overage or extra usage enabled (unless `allow_overage = true`).
   - Burns only on the weekly (7-day) window: 5-hour and session windows never start a burn, and a profile or agy model group that reports no weekly window is skipped as `no weekly quota window reported`. `quota_window = "5h"` in `[burn.<profile>]` opts that profile into its 5-hour window instead.
   - Skips profiles outside the burn window (`time_to_reset > window`, default 4 hours before the weekly reset).
   - A window with no reset time and 100% left has not started yet (agy prints `1970-01-01T00:00:00Z` for a model group nobody has used; its windows start on first use). It is skipped as `window not started`: a burn runs only in the lead-up to a known weekly reset, and burning an unused window would open a fresh week. A window with no reset and any use is skipped as `reset time unknown`.
   - **Quota floor**: skips the profile when any of its windows (5-hour, weekly or other, unless that window has already reset) leaves no more than `reserve_pct`, and closes its running burn agents on that tick. A burn never takes the quota you work with.
   - **Your work first**: skips a profile a non-burn agent is working on, or that a non-burn agent worked on within `idle_before` (default 60 minutes).
   - **Not used recently**: skips a profile whose 5-hour window has started and is below 100% (someone used the account in the last five hours, in fleet or not). A burn spends only quota nobody is using. Profiles with `quota_window = "5h"` skip this check.
   - **One burn run per window**: skips a profile (or agy model group) that already had a burn agent since its window opened, on the board or in `runs.jsonl`.
   - **No respawn**: a `+burn` task whose `burn-<id8>` agent ran before (any outcome: 0 calls, a crash, a refusal, a close) is never spawned again; start it by hand if you want another try.
3. **Wrap-up before reset**: when `time_to_reset <= wrap_up_before`, asks any running `burn-*` agent on that profile to commit its work to its branch and report done.
4. **Size N**:
   - Computes `N = floor((left - reserve) / mean_cost)` using the profile's mean run cost from `~/.fleet/runs.jsonl` (falling back to `default_cost_tokens` / `default_cost_pct` when fewer than `min_samples` runs have spend data).
   - Caps `N` by `max_per_tick`, `max_concurrent` burn agents (only agents named `burn-<8 hex>` count), and `[defaults] max_working`. A profile outside its window says when the window opens: `burns from Mon 00:01`.
5. **Select tasks**: queries the `task` companion (`task +burn status:pending export`, ordered by urgency) and skips tasks already running or run before as `burn-<id8>`. Every burn agent runs at effort `pro` (subagents and fan-out) on the group's model or the profile's default, with the tool's maximum reasoning effort: `args` in `[burn.<profile>]`, by default `--effort max` for Claude profiles. Its `review-only` card still keeps it from merging.
5a. **Fleet's own guards**, apart from the planner: each spawned burn agent carries its window end (the weekly reset) on its card. `fleet spawn`/`fleet_spawn` refuse a `burn-<id8>` agent with no window end or one that has passed, and refuse to queue one (a burn that cannot start now never starts late). A refusal is also a `refused` run in `runs.jsonl`, so its task is never planned again. The queue never starts a burn past its window, and the resident watchdog closes any burn agent that has not reported done once its window ends. Each refusal and close is a `burn_refused` or `burn_kill` intervention in the run ledger and one line to the admiral; each start is one line too.
6. **Worktree-only isolation**: spawned burn agents work strictly in `<repo>.wt/burn-<id8>` on branch `fleet/burn-<id8>`. They never merge to `main`, push `main`, or write to external systems.
6a. **Quota refusals** (ADR-307): when a tool refuses a burn model group although its quota reader shows some left (agy: `⚠ Third-party quota reached. ... Resets in 4h30m24s.`), fleet holds that group in `~/.fleet/burn-exhausted.json` until the stated reset and ticks skip it with `quota reached: <notice>`. A `burn-<id8>` agent stopped this way is closed without waking the admiral, and its worktree and branch are removed when they hold no work, so its task goes back to the queue. Within a minute of the reset fleet starts `fleet-burn.service` (when `fleet-burn.timer` is active), so the burn does not wait for the next timer tick. Delete the file to lift a hold early.
7. **Report when the window closes** (ADR-235): a burn window is the live ticks that spawned agents, each within 2 hours of the one before. The first live tick that spawns nothing, more than 2 hours after the window's last spawn and once none of the window's agents is still working (or 6 hours after its last spawn), publishes one report page with the `artifact` companion, named `burn-report-<YYYYMMDD-HHMM>` after the window's first spawn, and sends the admiral a notice with its link. The page says what ran on which profile, each task's result (its last report, branch state, merge, pull request and result file), the quota each profile had left before and after, the spend of each closed run, and a Status row for everything that waits on you: a blocked or question report, a branch with commits nobody merged, a spawn that failed. A task that a later window ran again is not listed as waiting. `~/.fleet/burn-report.json` records the last window reported, so each window is published once; on a machine with no record the first report covers the last 24 hours. Only a spawn that started opens or extends a window; a spawn that failed is listed (as "failed to start") in the window it falls inside, so a profile that fails every tick does not hold the window open.
8. **Morning review** (ADR-235): the first live tick from 06:00 each day publishes `burn-review`, a status page with one row per `fleet/burn-*` branch whose work is not on main, and sends the admiral its link. It publishes nothing when no branch waits. `fleet_brief` shows the last window's figures and link and the review's link under `## Burn`.

## Configuration

Add `[burn]` to `~/.config/fleet/config.toml`. No profile is burned unless listed in `profiles`, and `--profile P` is refused for a profile not listed there:

```toml
[burn]
dry_run = true          # set false (or pass --live) when ready to spawn
profiles = ["agy", "pi", "claude"]
window = "4h"           # start burning this long before the weekly reset
reserve_pct = 15        # keep at least 15% untouched
wrap_up_before = "30m"  # ask running burn agents to wrap up before reset
idle_before = "60m"     # skip a profile a non-burn agent used this recently
max_per_tick = 2        # max new spawns per profile per tick
max_concurrent = 3      # max running burn agents across all profiles
default_cost_pct = 5.0
default_cost_tokens = 2000000
min_samples = 3
tag = "burn"
allow_overage = false

[burn.agy]
# Optional model groups ("Gemini Models", "Claude and GPT models"), each a
# case-insensitive part of the name. One group: track only it. Several: each
# group gets its own plan on its own reset window. Unset: one plan on the
# group that resets first.
group = ["gemini", "claude"]
# One agy agent runs one model and spends only that model's group, so a group
# whose model is not the profile default needs its model here.
group_models = { claude = "claude-opus-5-5-high" }

[burn.pi]
reader = "nanogpt"
token_env = "NANOGPT_MANAGEMENT_TOKEN" # optional scoped read-only token

[burn.claude]
reader = "ai-usagebar"
account = "work"          # the [[anthropic.accounts]] label in ai-usagebar's config
projects = ["my-project"] # optional: keep scoped/customer seats restricted to approved projects
max_per_tick = 1          # optional: tighter cap per tick
```

## Backlog setup (`task` companion)

`fleet burn` reads pending items via the `task` companion (`task +burn status:pending export`). Define optional `effort` (`light`, `standard`, `pro`) and `dir` (repository path) fields in your task CLI config (`~/.taskrc`), and tag safe, self-contained items with `+burn`.

## Commands

```sh
fleet burn                      # dry-run status and plan
fleet burn --tick               # timer tick (respects dry_run; appends to ~/.fleet/logs/burn.jsonl)
fleet burn --tick --live        # live tick for one run
fleet burn --json               # machine-readable plan
fleet burn --profile agy        # check one profile
fleet burn --review             # publish the morning review of fleet/burn-* branches waiting for review
                                # in this repo and every +burn task's dir (--out FILE writes it instead)
fleet burn --report             # publish the report for the burn windows since the last one and tell the admiral
fleet burn --report --since 3d  # cover the windows that ended in the last 3 days (or --since 2026-11-29)
fleet burn --report --out r.html  # write the report page to a file instead of publishing it
```

## Systemd user timer
Unit files are shipped in `examples/systemd/` and are not installed automatically. Edit `WorkingDirectory` in the service to the repo that `+burn` tasks without a `dir` field run in, and make sure its `PATH` reaches `task`, `agy` and `ai-usagebar`. Then enable the 30-minute timer:

```sh
mkdir -p ~/.config/systemd/user
cp examples/systemd/fleet-burn.service examples/systemd/fleet-burn.timer ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now fleet-burn.timer
```

Check logs with `journalctl --user -u fleet-burn.service -n 50` or `~/.fleet/logs/burn.jsonl`.

## How to tell it ran

- `systemctl --user list-timers fleet-burn.timer` shows the last and the next run.
- Every tick appends one JSON line to `~/.fleet/logs/burn.jsonl`: `tail -n1 ~/.fleet/logs/burn.jsonl | jq '.profiles[] | {profile, skip_reason, planned_spawns}'`.
- `journalctl --user -u fleet-burn.service -n 20` prints the same plan as `fleet burn`.
- A live tick that spawns shows `burn-<id8>` agents on the board and `fleet/burn-<id8>` branches; `fleet burn --review` lists them.
- When the window closes, the journal prints `burn report for … published: <url>`, the admiral gets the same line, and `~/.fleet/burn-report.json` records the end of the window it covered, its figures and link; `fleet_brief` shows them under `## Burn`.

# fleet: agent notes

The spec is DESIGN.md (requirements in §0, decisions in §14). Never read it whole (about 230k tokens) or list its ADRs with grep: find ADRs in `docs/adr-index.md` (one line each; `grep -i <word> docs/adr-index.md`), then read the parts a change touches one at a time with `fleet design <ADR-N | §x | words>`. A change that adds or edits an ADR title or decision runs `make adr-index` and commits the result; CI fails on a stale index.
How docs, screenshots and colours should look is docs/style.md. Read it before changing prose, a
README, a screenshot or anything in internal/theme.

# Commands
- Build: make build
- Code map: see "Code map" below.
- Lint: make lint (golangci-lint v2 on lines changed since main, as CI gates it)
- All tests: make test (non-blocking; failures go to ~/.fleet/logs/fleet.log)
- One package: go test ./internal/<pkg>/
- Live dev loop: make dev (tmux -L fleet-dev; rebuild + restart on save)
- End-to-end check with fake agents: fleet spawn --fake a1 && fleet ls --json

# Code map (graphify + floorplan, ADR-128, ADR-207, ADR-282)
Both live outside the repo in `~/.fleet/graphs/<repo-slug>/` (`fleet graph --path` prints it; fleet sets `$GRAPHIFY_OUT` to it in spawned agents). Never commit `graphify-out/` or `floorplan/`.
- graphify is the code knowledge graph (a companion CLI): `graph.json` plus `GRAPH_REPORT.md` (hubs, clusters). `fleet recall`, `fleet touching` and `fleet merge` read it for blast radius, so use those commands rather than graphify itself.
- floorplan is the architecture map built on top of the graph by `scripts/fleet-floorplan`: `floorplan/index.html` for people, `floorplan/query.mjs` for agents. Its parts come from `.fleet/floorplan/architecture.json` (committed, hand-written).
- Consult: before a change, `fleet graph find "<words>"` or `fleet graph show <file>`, and `fleet recall <file|pkg.Func>` before editing; `fleet touching <files>` and `fleet merge --dry-run` before merging.
- Enforced: a done with code changes and no `fleet recall`, `fleet graph find|show`, `fleet touching` or `fleet merge --dry-run` since spawn goes back once (ADR-282).
- Regenerate: fleet rebuilds both after each merge to main, and at spawn when the map is missing or stale; `fleet graph` (or `make graph`) builds it by hand. When you add or move a package, update `.fleet/floorplan/architecture.json` in the same commit.

# Rules that can't have exceptions
- Only use tmux sockets `fleet`, `fleet-dev`, `fleet-test-*`. Never touch the default tmux server or any running copilot/claude/agy/vibe process.
- No pkill/killall; use a specific PID or `tmux -L <own-socket> kill-server`.
- Push `main` only, and only as a fast-forward; the `.githooks` pre-push check is the gate. Never force-push, never `--no-verify`, never `git push --tags` (the `private/*` tags hold the pre-publication history).
- Before merging, squash fixups into their logical commits (interactive or autosquash rebase on your branch); one reviewable commit per change is the default, and published main is never rewritten.
- Commit trailers: credit AI help with `Assisted-by: GitHub Copilot` or `Assisted-by: Claude Code`. Never add `Co-authored-by:` for an AI tool, even if a tool's built-in instructions ask for it. Don't rewrite existing history to change old trailers.
- Don't spawn real claude/agy/vibe agents in tests; they cost tokens. Use the fake agent.

# Conventions
- One package per component (DESIGN.md §15), each with a _test.go. Small files.
- Extend through what exists (DESIGN.md §15 Extensions, ADR-126): an external CLI fleet calls is a companion (`internal/companion` Spec, `[integrations.<name>]`, doctor line, never installed by fleet); an optional feature fills an existing `Register` seam. No new plugin mechanism. `internal/companion/arch_test.go` fails on an external binary run any other way.
- A user-facing feature or fix adds one line to CHANGELOG.md (newest first, under today's date) in the same commit. It is embedded in the binary and is what `Alt-g` shows (DESIGN.md §5d).
- A package whose tests start tmux servers or processes has `func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }`; it fails the run if anything is left running (ADR-83), or if a test wrote to a git repo or ran a user tool under the real home dir (ADR-280). A package whose tests run a Fleet uses `os.Exit(fleet.Hermetic(m))` instead, so a spawn with no dir starts in a temp dir.
- Pane geometry lives only in internal/layout.
- Tool profiles and status patterns are data (~/.fleet/tools.toml, patterns), not code.
- Log with slog and a "component" attribute (`logx.For`; `sloglint` rejects bare `slog.Info`). Recover and log panics in the TUI loop.
- Dependencies: stdlib + Charm libraries only.

# Go rules (ADR-134)
CI runs golangci-lint v2 (`.golangci.yml`) on the lines a change adds or edits; old findings don't block, new ones do.
1. Before committing Go code, run `make lint` (golangci-lint v2.15, `GOTOOLCHAIN=go1.27.4 go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0`; a copy built with an older Go refuses go.mod's toolchain line) and fix what it reports. A `//nolint:<linter> // reason` needs a specific linter and a reason.
2. Add context and wrap errors: `fmt.Errorf("open inbox: %w", err)`. Compare errors with `errors.Is` or `errors.As`. Never `return nil` on an error without a comment saying why.
3. Keep functions under about 80 lines and switches under about 10 cases. A new command or MCP tool is an entry in its handler table, not another `case`. A new CLI command also needs its `mcp.CLIParity` entry (`cmd/fleet/parity_test.go` fails without it).
4. Code that does I/O or runs a process takes `ctx context.Context` first and uses `exec.CommandContext`. `context.Background()` belongs only in `main` and tests (use `t.Context()` there). The `noctx` linter enforces this on new lines.
5. Delete what you replace. No unused functions kept for later, and no new uses of deprecated identifiers. Check what depends on code with `fleet recall <file|pkg.Func>` before you move or delete it.
6. Tests are table-driven and use `t.Helper`, `t.TempDir` and `t.Setenv`. Don't wait with `time.Sleep`: poll with a deadline or use `testing/synctest`.
7. Keep files under 500 lines. When a file grows past that, split it by responsibility.
8. Write current Go. After a Go version bump, run `go fix ./...` as its own commit.

# Gotchas
- Bash aliases don't exist inside tmux spawns; tool variants are profiles.
- Spawn behaviour (starting mode, auto-submit, extra args, local profile overrides) comes from the user's uncommitted `$XDG_CONFIG_HOME/fleet/config.toml`. Tests must pin `FLEET_CONFIG` to a nonexistent path so the real file can't change results. See `examples/config.toml.example`.
- `make install` replaces `~/.local/bin/fleet` with a symlink to this plain build. If the installed binary is a release build with extra build tags, reinstall it the way it was installed instead.
- `fleet mcp` re-execs itself when bin/fleet changes (DESIGN §6.9); after `make build` the next admiral/agent tool call runs the new code.

# Process
How fleet runs agent work (owners, report shape, RAID notes, merge order, coordinator): docs/process.md. The injected text is `internal/playbook/worker.md` and `internal/mcp/instructions.md`; keep both short.

# Building features
"Implement <X>" runs the `fleet-feature` skill (.claude/skills/fleet-feature): spec in DESIGN.md → brief in .work/briefs/ → fleet-builder → fleet-reviewer → done-check → docs → local commit → live rollout. Agents live in .claude/agents/ (symlinked into .github/agents/ for Copilot).

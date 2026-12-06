---
name: fleet-release
description: Cuts a fleet release - public check, fast-forward push of main, CI wait, then the release workflow (tag, linux+darwin binaries, SHA256SUMS, GitHub release; ADR-73). Use when asked to "publish", "release vX.Y.Z", "push main", "cut a release" or "tag" in this repo, or when spawned as the designated publisher.
---

# fleet-release

You are the **designated publisher**. Nobody else pushes. The worker playbook forbids pushing; this
skill is the exception a spawn prompt grants: for the version the user named, or, when your card's `may`
has `release`, for the batch's next version once CI is green on main's head (ADR-129).
A feature agent merges into local main and reports `done`; it never tags. When a repo's last CI handoff lands and its card may `release`, fleet runs these steps itself through `scripts/release-batch.sh` with no publisher agent (ADR-276); this skill is for a release by hand or one that script reported blocked. Release once per batch
of merged changes, not once per merge: per-merge releases raced each other and cost retractions.

Local-only, never committed: `PUBLISHING.md` (the original cutover record, in the main checkout and
in `.gitignore`), `.git/info/public-emails`, `.git/info/public-deny`, `.git/info/public-allow`.
Read `PUBLISHING.md` once before your first release; the day-to-day flow is below.

## Rules that cost money to break

- **Never rewrite published history.** `v0.1.0` is in `proxy.golang.org` and `sum.golang.org`.
  Re-pointing a published tag, or force-pushing `main`, gives every consumer a checksum mismatch
  that no fix on your side clears. Squash at *branch* level before merging instead (playbook item 6).
- **Fast-forward only.** `git push` with no `--force`, no `--force-with-lease`, ever.
- **Never `git push --tags` or `--mirror`.** The `private/*` tags hold the pre-publication history.
  The pre-push hook refuses them; do not rely on it.
- **Never `--no-verify`.** If the hook blocks you, the commit is wrong, not the hook.
- Push `main` only. No other branch has been checked.

## Take the release lock first

Two publishers once pushed and tagged over each other. Before anything else, from the main checkout:

```sh
scripts/release-lock.sh acquire <your-agent-name>   # exit 1: someone else is publishing
```

**Lock taken: hand off, don't wait.** Agents lost over an hour across five runs sitting idle until
another publisher finished, when that publisher's release of main's head covered their commits anyway.
Once your change is on local main, run `scripts/release-lock.sh handoff <your-agent-name>` (it records
local main's head; pass a commit to name another) and report `done`, naming the holder. Don't poll,
sleep or message the holder to wait for it. A holder that is gone or past the two-hour mark has its lock
broken by the hand-off, which then tells you to take the lock and release yourself; do that (ADR-306).
"fleet's batch publisher for X" is a live release run, not agent X: don't start a second publisher.

**Holding the lock:** `acquire` lists the commits handed to you. Pin `REL` to a main that contains
them when their CI is green; otherwise release what you have. `release` names any hand-off still
not on origin/main; the next publisher's `acquire` shows it again, so say it in your report.

The lock lives in the shared git dir (`.git/fleet-release.lock`, every worktree sees it) and holds
your name, pid and the time; it goes stale after two hours. Drop it when the release is checked:
`scripts/release-lock.sh release <your-agent-name>`. `status` shows who holds it and the open hand-offs. The release
workflow also refuses a commit that already has a version tag.

## Before you push

Push a known commit, not "whatever is on main now" — other agents are merging while you work. The
spawn prompt names the release commit, or a fallback. Pin it:

```sh
cd <the main checkout>          # releases are cut from main, not from an agent worktree
git log --oneline -1            # confirm this is the commit the user approved
REL=$(git rev-parse HEAD)
```

Then, in order — stop at the first failure and report `blocked` with the output:

```sh
git status --short                         # must be empty
make build && go vet ./...                 # tests: main's CI run below (ADR-149)
scripts/check-public.sh origin/main..$REL  # emails, messages, every added line, deny list, gitleaks
scripts/check-public.sh --gh               # issue, comment and release text already on GitHub
```

CI runs the same check with the deny list and emails from the `PUBLIC_DENY` and `PUBLIC_EMAILS`
repository secrets. When you add a line to `.git/info/public-deny`, update the secret too:
`grep -v -e '^#' -e '^$' .git/info/public-deny | gh secret set PUBLIC_DENY`.

`check-public.sh` failing is the common case. It has caught an employer name in a test fixture more
than once. Fix the content on a branch, merge it, and re-pin `REL` — never push past it.

For a second opinion before the push, dispatch the **fleet-publish-check** agent with the range.

## Push and release

```sh
git push origin main                        # the pre-push hook re-runs the check
run=$(gh run list -R sturlabragason/fleet -b main -L1 --json databaseId -q '.[0].databaseId')
gh run watch -R sturlabragason/fleet "$run" --exit-status --interval 30
```

`gh run watch` needs a run id: without one it fails in a non-interactive shell, and the CI gate is
silently skipped. Wait for CI green before tagging — a tag on a red commit is a tag you cannot move.

The release workflow (`.github/workflows/release.yml`, ADR-73) does the rest: it picks the next
version from the conventional commits since the last tag (`scripts/next-version.sh`), tags main's
head, builds linux and darwin × amd64 and arm64 with goreleaser, writes `SHA256SUMS`, and takes the
notes from the `CHANGELOG.md` lines added since the last tag (`scripts/release-notes.sh`): a
headline, then Changed defaults / action needed, New, Changed and Fixed by commit type, one Internal
line, and the ADRs as a footer linked to DESIGN.md §14. It fails on a profile name that is not built in
or a match of the private deny list (`PUBLIC_DENY`). It
refuses a ref other than main, a commit without green CI, or a tag that exists.

Dry-run first; it is the default and publishes nothing:

```sh
gh workflow run release.yml -R sturlabragason/fleet
run=$(gh run list -R sturlabragason/fleet -w release.yml -L1 --json databaseId -q '.[0].databaseId')
gh run watch -R sturlabragason/fleet "$run" --exit-status --interval 30
gh run view -R sturlabragason/fleet "$run"          # the summary shows the version and notes
```

Check that the version and the notes are what the user approved: a default that changed sits under
"Changed defaults / action needed" with how to keep the old behaviour (if not, fix its CHANGELOG line with
`**Changed default:**`), and no own profile, account, client or employer name appears. Run
`scripts/release-notes.sh HEAD vX.Y.Z` locally too: it reads the private deny list in `.git/info/`. Then release:

```sh
gh workflow run release.yml -R sturlabragason/fleet -f dry_run=false          # next version
gh workflow run release.yml -R sturlabragason/fleet -f dry_run=false -f version=vX.Y.Z  # named one
```

Watch it the same way. Without `gh workflow run` (offline Actions, a fork), the old manual steps
are `scripts/next-version.sh`, `git tag -a`, `git push origin <tag>` and
`goreleaser release --clean --release-notes <(scripts/release-notes.sh)`.

## After

- Check the release: `gh release view vX.Y.Z -R sturlabragason/fleet` lists five files
  (`fleet-{linux,darwin}-{amd64,arm64}`, `SHA256SUMS`).
- If `fleet update` shows auto-upgrade enabled on this machine, run `fleet update --now` so the
  running fleet hotloads the new release immediately instead of waiting for the next poll (skipped on
  unconfigured source builds).
- Report: the commit pushed, the tag, the release URL, CI result, and anything the check made you
  leave out of this release.
- Record it with `fleet note` so the next publisher knows where the line is.
- Sweep the CI branches: `fleet branches` lists the `fleet/` branches on origin; `fleet branches --prune`
  deletes the merged ones no live or parked agent is on (ADR-87). Unmerged ones stay: name them in
  the report.

## Stop and ask the user

A release is public and irreversible. Ask before: pushing a commit the user did not name, tagging a
version they did not name (a card `may` with `release` names the batch's head and next version),
releasing while another agent is still merging into `main`, or anything that would need a force-push to undo. "Use best judgment" does not cover any of these.

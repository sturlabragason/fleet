#!/usr/bin/env bash
# Tests for scripts/release-lock.sh against a throwaway repo and worktree.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script=$(realpath "${1:-$here/release-lock.sh}")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME=$tmp GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.org GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.org
unset FLEET_RELEASE_LOCK_TTL
# A fake fleet: `fleet info X` succeeds only for agents listed in $tmp/live.
mkdir -p "$tmp/bin" && printf '#!/bin/sh\ngrep -qx "$2" %q\n' "$tmp/live" >"$tmp/bin/fleet" && chmod +x "$tmp/bin/fleet"
export PATH=$tmp/bin:$PATH
printf 'a\nb\n' >"$tmp/live"
failed=0
d=$tmp/r
git init -q -b main "$d" && git -C "$d" commit -q --allow-empty -m base
git -C "$d" worktree add -q "$tmp/wt" -b other

ok() { if "${@:2}" >/dev/null 2>&1; then :; else echo "FAIL: $1"; failed=1; fi; }
no() { if "${@:2}" >/dev/null 2>&1; then echo "FAIL: $1"; failed=1; fi; }
at() { (cd "$1" && "$script" "${@:2}"); }

no "status free" at "$d" status
ok "a acquires" at "$d" acquire a
ok "a re-acquires" at "$d" acquire a
no "b blocked from another worktree" at "$tmp/wt" acquire b
no "b can't release a's lock" at "$tmp/wt" release b
ok "status held" at "$tmp/wt" status
ok "a releases" at "$d" release a
ok "b acquires after release" at "$tmp/wt" acquire b
ok "stale lock taken" env FLEET_RELEASE_LOCK_TTL=-1 bash -c "cd '$d' && '$script' acquire a"
[[ $(at "$d" status | sed -n 's/^agent=//p') == a ]] || { echo "FAIL: holder after stale take"; failed=1; }
no "c blocked while a is live" at "$d" acquire c
printf 'b\n' >"$tmp/live"
ok "c takes the lock of gone agent a" at "$d" acquire c
sed -i 's/^host=.*/host=elsewhere/' "$(git -C "$d" rev-parse --path-format=absolute --git-common-dir)/fleet-release.lock"
printf '' >"$tmp/live"
no "a lock from another host is not taken as gone" at "$d" acquire a
lockf="$(git -C "$d" rev-parse --path-format=absolute --git-common-dir)/fleet-release.lock"
rm -f "$lockf"
ok "x acquires watching this shell" env FLEET_RELEASE_LOCK_PID=$$ bash -c "cd '$d' && '$script' acquire x"
no "a gone agent's lock is kept while its watched process runs" at "$d" acquire a
sed -i 's/^watch=.*/watch=999999999/' "$lockf"
printf 'x\n' >"$tmp/live"
ok "a lock whose watched process died is gone, though its agent lives" at "$d" acquire a

# Hand-off: b leaves its commit for the holder, who sees it until origin/main has it.
rm -f "$(git -C "$d" rev-parse --path-format=absolute --git-common-dir)/fleet-release.lock"
git -C "$d" commit -q --allow-empty -m "feat: b's change"
git -C "$d" update-ref refs/remotes/origin/main HEAD~1
printf 'a\n' >"$tmp/live"
ok "a acquires for hand-off" at "$d" acquire a
ok "b hands off" at "$tmp/wt" handoff b
at "$d" status | grep "feat: b's change (from b)" >/dev/null || { echo "FAIL: status lists the hand-off"; failed=1; }
at "$d" release a 2>&1 | grep "feat: b's change" >/dev/null || { echo "FAIL: release warns about an unreleased hand-off"; failed=1; }
at "$d" acquire a | grep "handed off to you" >/dev/null || { echo "FAIL: next acquire shows the hand-off"; failed=1; }
git -C "$d" update-ref refs/remotes/origin/main main
at "$d" release a 2>&1 | grep "b's change" >/dev/null && { echo "FAIL: a released hand-off is dropped"; failed=1; }
no "handoff of a bad commit fails" at "$d" handoff b nosuchcommit

# A hand-off to a holder that is gone breaks its lock instead of waiting for nobody.
at "$d" release a >/dev/null 2>&1
printf 'g\n' >"$tmp/live"
ok "g acquires" at "$d" acquire g
printf '' >"$tmp/live"
at "$tmp/wt" handoff b | grep "take it yourself" >/dev/null || { echo "FAIL: hand-off to a gone holder frees the lock"; failed=1; }
no "the gone holder's lock is broken" at "$d" status
# A watched lock names fleet's batch publisher, not only the agent it is for.
ok "x acquires as a publisher" env FLEET_RELEASE_LOCK_PID=$$ bash -c "cd '$d' && '$script' acquire x"
at "$d" status | grep "batch publisher for x" >/dev/null || { echo "FAIL: status names the batch publisher"; failed=1; }
at "$tmp/wt" handoff b | grep "batch publisher for x" >/dev/null || { echo "FAIL: hand-off names the batch publisher"; failed=1; }

[[ $failed == 0 ]] && echo "release-lock: ok"
exit $failed

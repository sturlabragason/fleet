#!/usr/bin/env bash
# Tests for scripts/gha-agent.sh against throwaway repos: the task guard, the prompt, the dry run
# and, when age is installed, the package -> apply round trip.
# The private-looking strings are built at run time so this file passes the public check itself.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
src=$(cd "$here/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME=$tmp XDG_CONFIG_HOME=$tmp/config GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.org GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.org
export PUBLIC_EMAILS=t@example.org
export GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=gc.auto GIT_CONFIG_VALUE_0=0 GIT_CONFIG_KEY_1=maintenance.auto GIT_CONFIG_VALUE_1=false
unset PUBLIC_DENY GITHUB_ACTIONS GITHUB_STEP_SUMMARY
PATH=$(tr ':' '\n' <<<"$PATH" | grep -v -e go/bin | paste -sd:) # keep gitleaks out of the unit test
failed=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; [[ ! -s $tmp/out ]] || sed 's/^/     /' "$tmp/out"; failed=1; }

# A minimal fleet-like repo: the two scripts and the public playbook files the prompt reads.
d=$tmp/repo
git init -q -b main "$d"
mkdir -p "$d/scripts" "$d/internal/playbook" "$d/.fleet" "$d/.git/info"
install -m 755 "$src/scripts/gha-agent.sh" "$src/scripts/check-public.sh" "$d/scripts/"
echo "PUBLIC PLAYBOOK" >"$d/internal/playbook/worker.md"
echo "PUBLIC REPO RULES" >"$d/.fleet/worker.md"
echo zebracorp >"$d/.git/info/public-deny"
git -C "$d" add -A && git -C "$d" commit -q -m base
git -C "$d" remote add origin https://github.com/sturlabragason/fleet.git
ga() { (cd "$d" && scripts/gha-agent.sh "$@"); }

guard() { # guard <pass|fail> <name> <task text>
  printf '%s\n' "$3" >"$tmp/task.md"
  local got=fail
  ga guard "$tmp/task.md" >"$tmp/out" 2>&1 && got=pass
  if [[ $got == "$1" ]]; then ok "guard $2"; else bad "guard $2: want $1, got $got"; fi
}
h=/home; u=/Users; t=gh; at=@; ado=dev.azure; ip=192.168
guard pass "clean task" "Fix the typo in README.md and run make build."
guard pass "this repo and its .fleet files" "See https://github.com/sturlabragason/fleet/issues/1 and .fleet/worker.md."
guard fail "home path" "Read $h/alice/notes.md first."
guard fail "mac home path" "Read $u/alice/notes.md first."
guard fail "tilde path" "Copy ~/.config/x into the repo."
guard fail "HOME variable" "Look in \$HOME/.fleet for the routes."
guard fail "fleet state file" "Use the rules in pinned.log."
guard fail "fleet state dir" "Summarise ~/.fleet/handoffs/a1.md."
guard fail "github token" "token $t""p_$(printf 'a%.0s' {1..36})"
guard fail "fine-grained token" "use github""_pat_11ABCDEFG"
guard fail "age identity" "AGE-SECRET""-KEY-1QQQ"
guard fail "email" "Mail bob${at}corp.dk when done."
guard fail "other repo" "Port the fix to https://github.com/acme/widgets."
guard fail "sibling repo with this repo's prefix" "Read https://github.com/sturlabragason/fleet-private or github.com/sturlabragason/fleet.x."
guard fail "ssh remote" "Clone git${at}gitlab.com:acme/x.git."
guard fail "ado org" "Open $ado.com/acme/project."
guard fail "parent path" "Edit ../other-repo/main.go."
guard fail "lan hostname" "Deploy to buildbox.lan."
guard fail "private ip" "Call $ip.1.20 from the test."
guard fail "private deny list" "Write the ZebraCorp report."
printf 'x%.0s' {1..17000} >"$tmp/big.md"
if ga guard "$tmp/big.md" >"$tmp/out" 2>&1; then bad "guard oversize: passed"; else ok "guard oversize"; fi

printf 'Mail bob%scorp.dk\n' "$at" >"$tmp/task.md"
GITHUB_ACTIONS=true ga guard "$tmp/task.md" >"$tmp/out" 2>&1
if grep -q corp "$tmp/out"; then bad "guard in CI prints no matched text"; else ok "guard in CI prints no matched text"; fi

echo "Fix the README typo." >"$tmp/task.md"
ga prompt "$tmp/task.md" main >"$tmp/prompt.md"
if grep -q "PUBLIC PLAYBOOK" "$tmp/prompt.md" && grep -q "PUBLIC REPO RULES" "$tmp/prompt.md" &&
  [[ $(tail -1 "$tmp/prompt.md") == "Fix the README typo." ]]; then ok "prompt"; else bad "prompt"; fi

if ga dispatch --agent a1 --task-file "$tmp/task.md" --dry-run >"$tmp/out" 2>&1 &&
  grep -q "would run: *$" "$tmp/out" && grep -q "gh workflow run fleet-agent.yml" "$tmp/out"; then
  ok "dry run passes a clean task"; else bad "dry run passes a clean task"; fi
printf 'Read %s/alice/x\n' "$h" >"$tmp/dirty.md"
if ga dispatch --agent a1 --task-file "$tmp/dirty.md" --dry-run >"$tmp/out" 2>&1; then
  bad "dry run refuses a sensitive task"; else ok "dry run refuses a sensitive task"; fi
git -C "$d" remote set-url origin https://github.com/acme/fork.git
if ga dispatch --agent a1 --task-file "$tmp/task.md" --dry-run >"$tmp/out" 2>&1; then
  bad "dry run refuses another origin"; else ok "dry run refuses another origin"; fi
git -C "$d" remote set-url origin https://github.com/sturlabragason/fleet.git

# The workflow keeps its safeguards and runs on the Gemini API key only, never a Copilot seat.
wf=$src/.github/workflows/fleet-agent.yml
missing=''
for want in '^  contents: read$' "if: github.repository == 'sturlabragason/fleet'" 'environment: fleet-agent' \
  'scripts/gha-agent.sh guard ' '::add-mask::' 'secrets.GEMINI_API_KEY' '"environmentVariableRedaction": {"enabled": true' \
  'commandPrefix = \["git push", "gh"\]' 'persist-credentials: false' 'age-encryption.org/v1' 'retention-days: 1'; do
  grep -qE -- "$want" "$wf" || missing+=" [$want]"
done
if grep -qiE 'copilot' "$wf"; then missing+=" [no copilot]"; fi
if [[ -z $missing ]]; then ok "workflow safeguards"; else echo "missing:$missing" >"$tmp/out"; bad "workflow safeguards"; fi

if ! command -v age >/dev/null; then
  echo "skip package/apply round trip: age is not installed"
  exit $failed
fi
age-keygen -o "$tmp/key" 2>/dev/null
recipient=$(age-keygen -y "$tmp/key")
export FLEET_AGENT_AGE_KEY=$tmp/key
base=$(git -C "$d" rev-parse HEAD)

run_job() { # run_job <dir> <file> <content>: a "CI checkout" that commits one change and packages it
  git clone -q "$d" "$1"
  mkdir -p "$1/$(dirname "$2")" && echo "$3" >"$1/$2"
  git -C "$1" add -A && git -C "$1" -c user.name=fleet-agent -c user.email=agent@users.noreply.github.com \
    commit -q -m "docs: change $2" -m "Assisted-by: Gemini CLI"
  printf 'all done\nfleet_report done: changed %s\n' "$2" >"$tmp/reply.md"
  (cd "$1" && scripts/gha-agent.sh package --base-sha "$base" --reply "$tmp/reply.md" --out "$1.out" --recipient "$recipient")
}

run_job "$tmp/job1" NOTES.md "hello" >"$tmp/out" 2>&1 || bad "package"
if grep -q "state=done commits=1" "$tmp/out" && ! tar -tf "$tmp/job1.out/result.tar.age" >/dev/null 2>&1; then
  ok "package writes only an encrypted result"; else bad "package writes only an encrypted result"; fi
if ga apply --agent a1 "$tmp/job1.out/result.tar.age" >"$tmp/out" 2>&1 &&
  [[ $(git -C "$d" show fleet/a1:NOTES.md) == hello ]] &&
  [[ $(git -C "$d" log -1 --format=%ae fleet/a1) == t@example.org ]] &&
  git -C "$d" log -1 --format=%B fleet/a1 | grep -q "Assisted-by: Gemini CLI" &&
  grep -q "fleet_report done: changed NOTES.md" "$tmp/out"; then
  ok "apply makes fleet/a1 under the local identity"; else bad "apply makes fleet/a1 under the local identity"; fi
if ga apply --agent a1 "$tmp/job1.out/result.tar.age" >"$tmp/out" 2>&1; then
  bad "apply refuses an existing branch"; else ok "apply refuses an existing branch"; fi

run_job "$tmp/job2" .github/workflows/x.yml "on: push" >/dev/null 2>&1
if ga apply --agent a2 "$tmp/job2.out/result.tar.age" >"$tmp/out" 2>&1 || git -C "$d" rev-parse -q --verify fleet/a2 >/dev/null; then
  bad "apply refuses a .github change"; else ok "apply refuses a .github change"; fi

run_job "$tmp/job6" T.md "key=$t""p_$(printf 'b%.0s' {1..36})" >/dev/null 2>&1
if ga apply --agent a6 "$tmp/job6.out/result.tar.age" >"$tmp/out" 2>&1 || git -C "$d" rev-parse -q --verify fleet/a6 >/dev/null; then
  bad "apply refuses a token in the changes"; else ok "apply refuses a token in the changes"; fi

run_job "$tmp/job3" LEAK.md "$h/alice/secret" >/dev/null 2>&1
if ga apply --agent a3 "$tmp/job3.out/result.tar.age" >"$tmp/out" 2>&1 || git -C "$d" rev-parse -q --verify fleet/a3 >/dev/null; then
  bad "apply drops a branch that fails the public check"; else ok "apply drops a branch that fails the public check"; fi

age -d -i "$tmp/key" "$tmp/job1.out/result.tar.age" | tar -C "$tmp" -xf - ./meta.txt
sed -i "s/^head_sha=.*/head_sha=$base/" "$tmp/meta.txt"
mkdir -p "$tmp/forged" && age -d -i "$tmp/key" "$tmp/job1.out/result.tar.age" | tar -C "$tmp/forged" -xf - && cp "$tmp/meta.txt" "$tmp/forged/"
if ga apply --agent a4 "$tmp/forged" >"$tmp/out" 2>&1; then bad "apply refuses a head that differs from meta"; else
  ok "apply refuses a head that differs from meta"; fi

git clone -q "$d" "$tmp/job5"
if (cd "$tmp/job5" && scripts/gha-agent.sh package --base-sha "$base" --out "$tmp/job5.o" --recipient "" >"$tmp/out" 2>&1); then
  bad "package refuses to run without a recipient"; else ok "package refuses to run without a recipient"; fi

exit $failed

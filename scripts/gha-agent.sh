#!/usr/bin/env bash
# Run one fleet agent turn as a GitHub Actions job on this repo (phase 0 PoC, see
# .github/workflows/fleet-agent.yml). The laptop side dispatches and applies; the job side
# builds the prompt and packages the result. The job has no write token: the code comes back as
# an age-encrypted git bundle artifact that the laptop checks and turns into a fleet/<agent> branch.
#
# Laptop:
#   scripts/gha-agent.sh dispatch --agent NAME --task-file FILE [--base main|fleet/X] [--dry-run] [--push]
#   scripts/gha-agent.sh collect  --agent NAME --nonce HEX [--push]     (after an interrupted dispatch)
#   scripts/gha-agent.sh apply    --agent NAME FILE.tar.age|DIR [--push]
#   scripts/gha-agent.sh guard    FILE                                   (what dispatch runs on the task)
# Job:
#   scripts/gha-agent.sh prompt   FILE BASE
#   scripts/gha-agent.sh package  --base-sha SHA --reply FILE --out DIR --recipient AGE_PUBKEY
#
# The age identity is $FLEET_AGENT_AGE_KEY (default: $XDG_CONFIG_HOME/fleet/gha-agent.key).
set -euo pipefail

REPO=sturlabragason/fleet
WORKFLOW=fleet-agent.yml
MAX_TASK_BYTES=16384
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d) # decrypted results and staging live here and go on any exit
trap 'rm -rf "$work"' EXIT

die() { echo "gha-agent: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null || die "$1 is not installed"; }
valid_agent() { [[ $1 =~ ^[a-z0-9][a-z0-9-]{0,39}$ ]] || die "agent name must match [a-z0-9][a-z0-9-]{0,39}"; }
valid_base() { [[ $1 == main || $1 =~ ^fleet/[a-z0-9][a-z0-9-]{0,39}$ ]] || die "base must be main or fleet/<name>"; }

# Guard rules for the task text: "name<TAB>ERE", matched case-insensitively. They come on top of
# scripts/check-public.sh (home paths, private IPs, emails and the private deny list).
secret_re="gh[pousr]_[a-z0-9]{20,}|github_pat_|\\bsk-[a-z0-9_-]{20,}|akia[0-9a-z]{16}|xox[abprs]-|-----begin [a-z ]*private key|age-secret-key-|eyj[a-z0-9_-]{10,}\\.[a-z0-9_-]{10,}|(password|passwd|secret|token|api[_-]?key)[[:space:]]*[:=][[:space:]]*[^[:space:]]{6,}"
rules=(
  "machine path	~/|\\\$\\{?HOME\\b|\\\$\\{?XDG_[A-Z_]+|/Users/[a-z]|(^|[[:space:]\"'(=])/(root|etc|var|opt|srv|mnt|home)/"
  "fleet state	pinned\\.log|decisions\\.log|routes\\.toml|handoffs?/|session-state|\\.copilot/|\\.claude/|\\.gemini/|\\.fleet/|fleet/config\\.toml"
  "secret	$secret_re"
  "hostname	\\b[a-z0-9-]+\\.(local|lan|internal|intranet|corp|home\\.arpa)\\b|\\blocalhost:[0-9]+|\\b127\\.[0-9]+\\.[0-9]+\\.[0-9]+"
  "other repo	github\\.com[/:][^/[:space:]]+/[^/[:space:]]+|git@[^[:space:]]+:|dev\\.azure\\.com|visualstudio\\.com|gitlab\\.|bitbucket\\.|\\.\\./"
)
# Cut out before matching: this repo (not fleet-<anything>) and its own committed .fleet/ files.
allow_repo='s#github\.com[/:]sturlabragason/fleet(\.git)?(\.?($|[^[:alnum:]._-]))#\2#gI'
allow_dotfleet='s#(^|[^~[:alnum:]_/])\.fleet/(worker\.md|repo\.toml|floorplan)(\.?($|[^[:alnum:]._-]))#\1\3#gI'

# guard FILE: refuse a task that could leak the user's setup or that is not about this repo.
# In CI the log is public, so a hit names the rule and line, never the text.
cmd_guard() {
  local f=${1:?usage: guard FILE} fail=0 rule name re hits
  [[ -s $f ]] || die "guard: task is empty"
  (($(wc -c <"$f") <= MAX_TASK_BYTES)) || { echo "gha-agent: guard: task is over $MAX_TASK_BYTES bytes" >&2; return 1; }
  local cut
  cut=$(sed -E -e "$allow_repo" -e "$allow_dotfleet" "$f")
  for rule in "${rules[@]}"; do
    name=${rule%%	*} re=${rule#*	}
    hits=$(grep -n -i -E -- "$re" <<<"$cut" || true)
    [[ -n $hits ]] || continue
    fail=1
    if [[ -n ${GITHUB_ACTIONS:-} ]]; then sed "s/:.*/: $name/; s/^/line /" <<<"$hits" >&2
    else sed "s/^/$name: line /" <<<"$hits" >&2; fi
  done
  (cd "$here/.." && "$here/check-public.sh" --text <"$f") || fail=1
  ((fail == 0)) || { echo "gha-agent: guard refused the task" >&2; return 1; }
  echo "gha-agent: guard passed" >&2
}

# prompt FILE BASE: the CI preamble, the repo's public playbook and the task. Nothing else.
cmd_prompt() {
  local f=${1:?usage: prompt FILE BASE} base=${2:?usage: prompt FILE BASE} root
  root=$(cd "$here/.." && pwd)
  cat <<EOF
# Fleet agent in GitHub Actions

You are one fleet worker agent, run once and non-interactively as a GitHub Actions job in a fresh
checkout of $REPO on branch $base. Nobody can answer a question while you run.
- Work only inside this checkout and only on this repository. Do not touch other repositories.
- You have no fleet tools, no admiral and no push rights. Skip the playbook's steps about
  fleet_report, fleet merge, pushing and CI handoff. Instead commit your finished work on the
  current branch: one commit, conventional subject, an "Assisted-by: Gemini CLI" trailer.
- Run the repo's build and static checks for what you changed (make build, go vet on the packages).
- Never print environment variables, tokens or credentials, and never write them into a file.
- End your final reply with exactly one line: fleet_report <done|blocked|question>: <headline>

EOF
  cat "$root/internal/playbook/worker.md"
  printf '\n'
  cat "$root/.fleet/worker.md"
  printf '\n## Your task\n\n'
  cat "$f"
}

# package: bundle the agent's commits, add its reply and report line, encrypt, keep a status line.
cmd_package() {
  local base_sha='' reply='' out='' recipient=''
  while (($#)); do
    case $1 in
      --base-sha) base_sha=$2; shift 2 ;;
      --reply) reply=$2; shift 2 ;;
      --out) out=$2; shift 2 ;;
      --recipient) recipient=$2; shift 2 ;;
      *) die "package: unknown argument $1" ;;
    esac
  done
  [[ -n $base_sha && -n $out ]] || die "package: --base-sha and --out are required"
  [[ $recipient == age1* ]] || die "package: --recipient must be an age public key (age1...); nothing is uploaded unencrypted"
  need age
  local stage=$work/stage
  mkdir -p "$stage"
  # The agent ran in this checkout: no hooks or fsmonitor from it run here.
  local git=(git -c core.hooksPath=/dev/null -c core.fsmonitor=false)
  if [[ -n $("${git[@]}" status --porcelain) ]]; then
    "${git[@]}" add -A && "${git[@]}" commit -q -m "chore: uncommitted changes from the CI agent" -m "Assisted-by: Gemini CLI"
  fi
  git merge-base --is-ancestor "$base_sha" HEAD || die "package: HEAD does not descend from the base"
  local n state report
  n=$(git rev-list --count "$base_sha..HEAD")
  report=$(grep -E '^fleet_report (done|blocked|question|progress): ' "${reply:-/dev/null}" 2>/dev/null | tail -1 || true)
  [[ -n $report ]] || report="fleet_report blocked: the agent ended without a report line"
  state=$(sed -E 's/^fleet_report ([a-z]+):.*/\1/' <<<"$report")
  ((n == 0)) || "${git[@]}" bundle create -q "$stage/agent.bundle" HEAD "^$base_sha"
  [[ -z $reply || ! -f $reply ]] || cp "$reply" "$stage/reply.md"
  printf '%s\n' "$report" >"$stage/report.txt"
  printf 'base_sha=%s\nhead_sha=%s\ncommits=%s\n' "$base_sha" "$(git rev-parse HEAD)" "$n" >"$stage/meta.txt"
  rm -rf "$out" && mkdir -p "$out"
  tar -C "$stage" -cf - . | age -r "$recipient" -o "$out/result.tar.age"
  [[ $(head -1 "$out/result.tar.age") == age-encryption.org/v1 ]] || { rm -rf "$out"; die "package: result is not age ciphertext"; }
  local status="fleet-agent: state=$state commits=$n (result is age-encrypted)"
  echo "$status"
  [[ -z ${GITHUB_STEP_SUMMARY:-} ]] || echo "$status" >>"$GITHUB_STEP_SUMMARY"
}

# apply: decrypt, verify the bundle against meta.txt, rebuild its commits under the local git
# identity on fleet/<agent>, and run the full public check before anything can be pushed.
cmd_apply() {
  local agent='' src='' push=0
  while (($#)); do
    case $1 in
      --agent) agent=$2; shift 2 ;;
      --push) push=1; shift ;;
      *) src=$1; shift ;;
    esac
  done
  valid_agent "$agent"
  [[ -e $src ]] || die "apply: no result at '$src'"
  local dir=$work/result br=fleet/$agent
  mkdir -p "$dir"
  if [[ -d $src ]]; then cp -r "$src/." "$dir/"; else
    need age
    local key=${FLEET_AGENT_AGE_KEY:-${XDG_CONFIG_HOME:-$HOME/.config}/fleet/gha-agent.key}
    [[ -r $key ]] || die "apply: no age identity at $key (set FLEET_AGENT_AGE_KEY)"
    age -d -i "$key" "$src" | tar -C "$dir" -xf -
  fi
  [[ -f $dir/meta.txt && -f $dir/report.txt ]] || die "apply: result has no meta.txt or report.txt"
  local base_sha head_sha commits
  base_sha=$(sed -n 's/^base_sha=\([0-9a-f]\{40,64\}\)$/\1/p' "$dir/meta.txt")
  head_sha=$(sed -n 's/^head_sha=\([0-9a-f]\{40,64\}\)$/\1/p' "$dir/meta.txt")
  commits=$(sed -n 's/^commits=\([0-9]\+\)$/\1/p' "$dir/meta.txt")
  [[ -n $base_sha && -n $head_sha && -n $commits ]] || die "apply: meta.txt is malformed"
  if ((commits == 0)); then cat "$dir/report.txt"; echo "gha-agent: no commits to apply" >&2; return 0; fi
  git cat-file -e "$base_sha^{commit}" 2>/dev/null || git fetch -q origin || true
  git cat-file -e "$base_sha^{commit}" 2>/dev/null || die "apply: base $base_sha is not in this repo"
  git rev-parse -q --verify "refs/heads/$br" >/dev/null && die "apply: branch $br already exists"
  git bundle verify -q "$dir/agent.bundle" >/dev/null 2>&1 || die "apply: bundle does not verify against this repo"
  git fetch -q "$dir/agent.bundle" HEAD
  local got
  got=$(git rev-parse FETCH_HEAD)
  [[ $got == "$head_sha" ]] || die "apply: bundle head $got is not the reported $head_sha"
  git merge-base --is-ancestor "$base_sha" "$got" || die "apply: bundle does not descend from the base"
  [[ $(git rev-list --count "$base_sha..$got") == "$commits" ]] || die "apply: commit count differs from meta.txt"
  [[ -z $(git rev-list --merges "$base_sha..$got") ]] || die "apply: bundle has merge commits"
  if git log --no-renames --name-only --format= "$base_sha..$got" | grep -q '^\.github/'; then
    die "apply: the agent changed .github/; refusing (review the bundle by hand)"
  fi
  local parent=$base_sha c
  for c in $(git rev-list --reverse "$base_sha..$got"); do
    parent=$(git log -1 --format=%B "$c" | git commit-tree "$c^{tree}" -p "$parent")
  done
  if git log -p --no-ext-diff --format= "$base_sha..$got" | sed -n 's/^+//p' | grep -q -i -E -- "$secret_re"; then
    die "apply: the agent's changes contain something that looks like a secret; nothing was applied"
  fi
  git branch "$br" "$parent"
  if ! "$here/check-public.sh" "$base_sha..$br"; then
    git branch -q -D "$br"
    die "apply: public check failed; $br was removed"
  fi
  echo "gha-agent: $br has $commits commit(s) on $(git rev-parse --short "$base_sha")" >&2
  if [[ -f $dir/reply.md ]]; then
    local keep
    keep=$(git rev-parse --absolute-git-dir)/gha-agent-$agent-reply.md
    cp "$dir/reply.md" "$keep"
    echo "gha-agent: the agent's reply is in $keep" >&2
  fi
  cat "$dir/report.txt"
  if ((push)); then git push -u origin "$br"; else echo "gha-agent: push with: git push -u origin $br" >&2; fi
}

check_origin() {
  local url
  url=$(git remote get-url origin 2>/dev/null || true)
  [[ $url =~ github\.com[:/]sturlabragason/fleet(\.git)?$ ]] || die "origin is not $REPO; this workflow only runs fleet-repo tasks"
}

cmd_dispatch() {
  local agent='' task='' base=main dry=0 push=()
  while (($#)); do
    case $1 in
      --agent) agent=$2; shift 2 ;;
      --task-file) task=$2; shift 2 ;;
      --base) base=$2; shift 2 ;;
      --dry-run) dry=1; shift ;;
      --push) push=(--push); shift ;;
      *) die "dispatch: unknown argument $1" ;;
    esac
  done
  valid_agent "$agent"
  valid_base "$base"
  [[ -f $task ]] || die "dispatch: --task-file is required"
  check_origin
  cmd_guard "$task" || exit 1
  local prompt=$work/prompt.md nonce
  cmd_prompt "$task" "$base" >"$prompt"
  (cd "$here/.." && "$here/check-public.sh" --text <"$prompt") || die "the assembled prompt failed the public check"
  nonce=$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')
  if ((dry)); then
    echo "gha-agent: dry run, prompt is $(wc -c <"$prompt") bytes; would run:" >&2
    echo "  gh workflow run $WORKFLOW --repo $REPO --ref main -f agent=$agent -f nonce=$nonce -f base=$base -F task=@$task" >&2
    return 0
  fi
  need gh
  gh workflow run "$WORKFLOW" --repo "$REPO" --ref main -f agent="$agent" -f nonce="$nonce" -f base="$base" -F task=@"$task"
  echo "gha-agent: dispatched fleet $agent $nonce" >&2
  cmd_collect --agent "$agent" --nonce "$nonce" "${push[@]}"
}

cmd_collect() {
  local agent='' nonce='' push=() id='' i
  while (($#)); do
    case $1 in
      --agent) agent=$2; shift 2 ;;
      --nonce) nonce=$2; shift 2 ;;
      --push) push=(--push); shift ;;
      *) die "collect: unknown argument $1" ;;
    esac
  done
  valid_agent "$agent"
  [[ $nonce =~ ^[0-9a-f]{12}$ ]] || die "collect: --nonce must be 12 hex digits"
  need gh
  for ((i = 0; i < 24; i++)); do
    id=$(gh run list --repo "$REPO" --workflow "$WORKFLOW" --event workflow_dispatch --limit 30 \
      --json databaseId,displayTitle -q ".[] | select(.displayTitle == \"fleet $agent $nonce\") | .databaseId" | head -1)
    [[ -z $id ]] || break
    sleep 5
  done
  [[ -n $id ]] || die "collect: no run named 'fleet $agent $nonce' after 2 minutes"
  echo "gha-agent: waiting for run $id" >&2
  gh run watch "$id" --repo "$REPO" --exit-status >/dev/null || echo "gha-agent: run $id did not succeed" >&2
  local dl=$work/download
  gh run download "$id" --repo "$REPO" -n "fleet-agent-$nonce" -D "$dl" || die "collect: run $id has no result artifact"
  cmd_apply --agent "$agent" "$dl/result.tar.age" "${push[@]}"
}

sub=${1:-}
shift || true
case $sub in
  guard | prompt | package | apply | dispatch | collect) "cmd_$sub" "$@" ;;
  *) sed -n '2,/^set -euo/{/^#/s/^# \{0,1\}//p}' "$0" >&2; exit 2 ;;
esac

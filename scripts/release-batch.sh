#!/usr/bin/env bash
# Pushes and releases a merged batch with no publisher agent (ADR-276): fleet runs it in the main
# checkout, as `release` in .fleet/repo.toml, once the repo's last CI handoff has landed and the
# card's may has release. The steps are the fleet-release skill's, without the questions:
# release lock, public check, fast-forward push, CI on main, release workflow, hotload.
# Env: FLEET_AGENT (the lock holder's name), FLEET_RELEASE_COMMIT (default: main's head).
# The last line printed is the outcome fleet reports.
set -euo pipefail
shopt -s inherit_errexit # a failed step inside $(publish) stops the script too

agent=${FLEET_AGENT:?FLEET_AGENT is not set}
rel=$(git rev-parse --verify "${FLEET_RELEASE_COMMIT:-main}^{commit}")
short=$(git rev-parse --short "$rel")

export FLEET_RELEASE_LOCK_PID=$$
if ! scripts/release-lock.sh acquire "$agent" >&2; then
	scripts/release-lock.sh handoff "$agent" "$rel" >&2
	echo "release lock held by another publisher: handed $short to it"
	exit 0
fi
trap 'scripts/release-lock.sh release "$agent" >&2 || true' EXIT

# remote_tag: the v* tag on origin that points at $rel, "" for none.
remote_tag() {
	git ls-remote --tags origin 'v*' | awk -v c="$rel" '$1 == c { sub("refs/tags/", "", $2); sub(/\^\{\}$/, "", $2); print $2; exit }'
}

# run_for <since> <workflow> <event> [branch]: the id of the newest run of workflow on $rel
# for event (and branch), created at or after since (UTC, ISO 8601; "" for any), waiting up
# to 5 minutes for it to appear. Event and branch are matched in jq: GitHub's --event,
# --branch and --commit filters can return nothing for a recent run for many minutes.
run_for() {
	local since=$1 wf=$2 ev=$3 br=${4:-} id
	for _ in $(seq 30); do
		id=$(gh run list --workflow "$wf" -L 100 --json databaseId,headSha,headBranch,event,createdAt \
			-q "[.[] | select(.headSha == \"$rel\" and .event == \"$ev\" and (\"$br\" == \"\" or .headBranch == \"$br\") and .createdAt >= \"$since\")][0].databaseId")
		[[ -n $id ]] && { echo "$id"; return 0; }
		sleep 10
	done
	echo "no $wf run on $short for $ev ${br:-}" >&2
	return 1
}

# publish: push $rel, wait for ci.yml on it, release it; prints the outcome line.
publish() {
	git fetch --quiet origin main
	if git merge-base --is-ancestor "$rel" origin/main && [[ -n $(remote_tag) ]]; then
		echo "$short is already pushed and released as $(remote_tag)"
		return 0
	fi
	scripts/check-public.sh "origin/main..$rel" >&2
	scripts/release-notes.sh "$rel" >/dev/null # the private deny list in .git/info
	git push --quiet origin "$rel:refs/heads/main" >&2
	local ci rr start
	ci=$(run_for "" ci.yml push main)
	if ! gh run watch "$ci" --exit-status --interval 30 >/dev/null; then
		# A newer push to main cancels this run (ci.yml concurrency): release main's new head instead.
		if [[ $(gh run view "$ci" --json conclusion -q .conclusion) == cancelled ]]; then
			git fetch --quiet origin main
			if [[ $(git rev-parse origin/main) != "$rel" ]] && git merge-base --is-ancestor "$rel" origin/main; then
				echo "CI on $short was cancelled by a newer push; releasing origin/main instead" >&2
				rel=$(git rev-parse origin/main)
				short=$(git rev-parse --short "$rel")
				ci=$(run_for "" ci.yml push main)
				gh run watch "$ci" --exit-status --interval 30 >/dev/null || { gh run view "$ci" --log-failed | tail -20 >&2; return 1; }
			else
				echo "CI run $ci on $short was cancelled" >&2
				return 1
			fi
		else
			gh run view "$ci" --log-failed | tail -20 >&2
			return 1
		fi
	fi
	start=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	gh workflow run release.yml -f dry_run=false >&2
	rr=$(run_for "$start" release.yml workflow_dispatch)
	gh run watch "$rr" --exit-status --interval 30 >/dev/null
	echo "released $(remote_tag) from $short (CI run $ci, release run $rr)"
}

# Commits handed to this holder while it published (another batch landed meanwhile) are on
# local main, not in $rel: publish main again for them, a few rounds at most.
out=()
for _ in 1 2 3; do
	out+=("$(publish)")
	git fetch --quiet origin main
	st=$(scripts/release-lock.sh status 2>/dev/null || true)
	[[ $st == "handed off, not on origin/main yet:"* ]] || break
	rel=$(git rev-parse main)
	short=$(git rev-parse --short "$rel")
done
fleet update --now >&2 || true # hotload the new release where auto-upgrade is on
echo "${out[*]}"

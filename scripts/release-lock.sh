#!/usr/bin/env bash
# One publisher at a time: a lock in the repo's common git dir, shared by every worktree.
# Usage:
#   scripts/release-lock.sh acquire <agent>   take the lock (exit 1 if another agent holds it)
#   scripts/release-lock.sh release <agent>   drop it (exit 1 if another agent holds it)
#   scripts/release-lock.sh handoff <agent> [commit]
#                                            lock taken: leave your merged commit (default: local
#                                            main) for the holder to release, then report done
#   scripts/release-lock.sh status            print the holder and hand-offs, exit 1 if free
# A lock older than FLEET_RELEASE_LOCK_TTL seconds (default 7200) is stale and may be taken,
# and so is one whose holder `fleet info` no longer knows on this host (the agent is gone);
# a hand-off breaks such a lock rather than queue behind it.
# The same agent may acquire again; that refreshes the time.
set -euo pipefail

ttl=${FLEET_RELEASE_LOCK_TTL:-7200}
lock="$(git rev-parse --path-format=absolute --git-common-dir)/fleet-release.lock"
queue=${lock%.lock}.handoff # lines: agent commit time

# Drop hand-offs already on origin/main, print the rest with a heading.
# shortcut: a hand-off appended during the rewrite can be lost; its commit is still on main, so
# the next release covers it. Lock the queue if hand-offs ever go missing in practice.
pending() {
	[[ -s $queue ]] || return 0
	local tmp a c t
	tmp=$(mktemp "$queue.XXXXXX")
	while read -r a c t; do
		git merge-base --is-ancestor "$c" origin/main 2>/dev/null || echo "$a $c $t"
	done <"$queue" >"$tmp"
	mv "$tmp" "$queue"
	[[ -s $queue ]] || return 0
	echo "$1"
	while read -r a c _; do echo "  $(git log -1 --format='%h %s' "$c" 2>/dev/null || echo "$c") (from $a)"; done <"$queue"
}

holder() { sed -n 's/^agent=//p' "$lock" 2>/dev/null || true; }
age() {
	local t
	t=$(sed -n 's/^time=//p' "$lock" 2>/dev/null || true)
	echo $(($(date +%s) - ${t:-0}))
}

# The holder is gone when the lock was taken on this host and fleet no longer knows the agent,
# A lock that names a process to watch is gone exactly when that process is: fleet's batch
# release (ADR-276) sets FLEET_RELEASE_LOCK_PID, as it outlives the agent it publishes for.
gone() {
	[[ $(sed -n 's/^host=//p' "$lock" 2>/dev/null) == "$(hostname)" ]] || return 1
	local w
	w=$(sed -n 's/^watch=//p' "$lock" 2>/dev/null)
	if [[ -n $w ]]; then
		if kill -0 "$w" 2>/dev/null; then return 1; fi
		return 0
	fi
	command -v fleet >/dev/null || return 1
	! fleet info "$1" >/dev/null 2>&1
}

# who: the holder as a person reads it. A watched lock is fleet's batch publisher (ADR-276),
# which outlives the agent it is named after and publishes every hand-off that reaches it.
who() {
	local w
	w=$(sed -n 's/^watch=//p' "$lock" 2>/dev/null)
	if [[ -n $w ]] && kill -0 "$w" 2>/dev/null; then
		echo "fleet's batch publisher for $(holder) (pid $w, still running)"
	else
		holder
	fi
}

# expired: the lock is older than the TTL or its holder is gone.
expired() { [[ $(age) -gt $ttl ]] || gone "$(holder)"; }

# take_over <seen> moves away the lock whose content was seen before it was judged expired (or
# own). mv is atomic: of two takers only one moves the old lock, and a lock written after seen
# goes back, so a fresh lock is never dropped on a stale judgement.
take_over() {
	local seen=$1
	if mv "$lock" "$lock.old.$$" 2>/dev/null; then
		# Moved a lock someone took after we read it: put it back.
		[[ $(cat "$lock.old.$$") == "$seen" ]] || ln "$lock.old.$$" "$lock" 2>/dev/null || true
		rm -f "$lock.old.$$"
	fi
}

write() {
	local tmp
	tmp=$(mktemp "$lock.XXXXXX")
	printf 'agent=%s\npid=%s\ntime=%s\nhost=%s\n' "$1" "$PPID" "$(date +%s)" "$(hostname)" >"$tmp"
	[[ -z ${FLEET_RELEASE_LOCK_PID:-} ]] || echo "watch=$FLEET_RELEASE_LOCK_PID" >>"$tmp"
	# ln is atomic and fails if the lock exists: two publishers can't both win.
	if ln "$tmp" "$lock" 2>/dev/null; then rm -f "$tmp"; return 0; fi
	rm -f "$tmp"
	return 1
}

case ${1:-} in
acquire)
	agent=${2:?usage: release-lock.sh acquire <agent>}
	for _ in 1 2 3; do
		if write "$agent"; then
			echo "release lock taken by $agent"
			pending "handed off to you; release a main that contains them:"
			exit 0
		fi
		seen=$(cat "$lock" 2>/dev/null || true)
		h=$(holder)
		[[ -n $seen && -n $h ]] || continue # released between ln and read: try again
		if [[ $h == "$agent" ]] || expired; then
			[[ $h == "$agent" ]] || echo "taking stale release lock from $h ($(age)s old, or the agent is gone)" >&2
			take_over "$seen"
			continue
		fi
		break
	done
	echo "release lock held by $(who) for $(age)s ($lock); don't wait and don't publish over them:" >&2
	echo "run '$0 handoff $agent' once your commit is on local main, then report done" >&2
	exit 1
	;;
release)
	agent=${2:?usage: release-lock.sh release <agent>}
	[[ -e $lock ]] || exit 0
	if [[ $(holder) != "$agent" ]]; then
		echo "release lock is held by $(holder), not $agent" >&2
		exit 1
	fi
	rm -f "$lock"
	echo "release lock dropped by $agent"
	pending "still not on origin/main, left for the next publisher:" >&2
	;;
handoff)
	agent=${2:?usage: release-lock.sh handoff <agent> [commit]}
	c=$(git rev-parse --verify "${3:-main}^{commit}")
	echo "$agent $c $(date +%s)" >>"$queue"
	# A hand-off to a holder that is gone would wait for nobody: break its lock instead.
	seen=$(cat "$lock" 2>/dev/null || true)
	if [[ -n $seen ]] && expired; then
		echo "release lock of $(holder) is stale or its holder is gone: broken" >&2
		take_over "$seen"
	fi
	if [[ -e $lock ]]; then
		echo "handed $(git log -1 --format=%h "$c") to $(who): its release of main covers it; report done"
	else
		echo "lock is free, so nobody will release this: take it yourself ('$0 acquire $agent') and release main"
	fi
	;;
status)
	pending "handed off, not on origin/main yet:"
	[[ -e $lock ]] || { echo "free"; exit 1; }
	echo "held by $(who) for $(age)s"
	cat "$lock"
	;;
*)
	sed -n '3,13s/^# \{0,1\}//p' "$0" >&2
	exit 2
	;;
esac

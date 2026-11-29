#!/usr/bin/env bash
# Check every build-tag combination fleet ships, on every OS it ships for,
# so a file behind a tag can't miss an API move (the Charm v2 port missed
# tag-gated overlay files). Tags are read from the //go:build lines of the tree
# it runs in, so a downstream overlay's merged tree checks its own tags too.
# Each tag alone and all together: go vet (tests included) on linux, go build
# on darwin and windows, whose binaries ship but whose tests never run.
#
#   scripts/build-tags.sh [PKG...]   default ./...
set -euo pipefail
cd "$(dirname "$0")/.."
pkgs=("${@:-./...}")
oses="linux darwin windows"
known='^(linux|darwin|windows|unix|freebsd|openbsd|netbsd|plan9|js|wasip1|ignore|cgo|amd64|arm64|386|arm|race|go1[.0-9]*)$'
mapfile -t tags < <(find . -name '*.go' -not -path './vendor/*' -print0 | xargs -0 sed -s -n '1,/^package /s#^//go:build ##p' |
  grep -oE '[A-Za-z_][A-Za-z0-9_.]*' | grep -vE "$known" | sort -u)
sets=("")
for t in "${tags[@]}"; do sets+=("$t"); done
if ((${#tags[@]} > 1)); then sets+=("$(IFS=,; echo "${tags[*]}")"); fi
fail=0
for os in $oses; do
  for s in "${sets[@]}"; do
    c=build; [[ $os == linux ]] && c=vet
    echo "$c GOOS=$os tags=${s:-none}"
    GOOS=$os go "$c" -tags "$s" "${pkgs[@]}" || fail=1
  done
done
exit $fail

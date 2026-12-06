package update

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	semverRE = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	tagRE    = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
)

// Parse reads a release tag vX.Y.Z with optional SemVer 2.0.0 build metadata
// (+...); build metadata is ignored for version precedence. Anything else (a
// git describe with -N-g..., a snapshot) is not a release.
func Parse(v string) ([3]int, bool) {
	m := semverRE.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// Newer reports whether release tag a is newer than b. A tag that does not
// parse is never newer, and nothing is newer than a tag that does not parse.
func Newer(a, b string) bool {
	x, ok1 := Parse(a)
	y, ok2 := Parse(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// EligibleFor says whether this binary may upgrade itself with an optional
// local build_command. Either a release build (main.channel = "release") or a
// build with build_command configured is eligible, provided version parses as
// a vX.Y.Z release tag (optional +build metadata allowed per SemVer 2.0.0).
func EligibleFor(version, channel, buildCmd string) (bool, string) {
	if strings.TrimSpace(buildCmd) == "" && channel != Channel {
		return false, "not a release build (built from source)"
	}
	if _, ok := Parse(version); !ok {
		return false, fmt.Sprintf("version %q is not a release tag", version)
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return false, "no release binary for " + runtime.GOOS
	}
	return true, ""
}

// Target is the release asset suffix for this machine: linux-amd64, ...
func Target() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Asset is the release file for target: fleet-linux-amd64,
// fleet-windows-amd64.exe.
func Asset(target string) string {
	if strings.HasPrefix(target, "windows-") {
		return "fleet-" + target + ".exe"
	}
	return "fleet-" + target
}

// exeExt is what an executable's name must end in here: Windows runs
// nothing without it.
func exeExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

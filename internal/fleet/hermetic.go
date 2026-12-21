package fleet

import (
	"os"

	"github.com/sturlabragason/fleet/internal/testenv"
)

// Hermetic is testenv.Main for a package whose tests run a Fleet: a spawn
// or adopt that names no dir starts in a temp dir, not the package's dir in
// the checkout where it would make a real worktree and branch, and the
// artifact companion is off, so the resident poll never reaches the real
// host; a test that wants it sets FLEET_ARTIFACT to a fake (ADR-280).
func Hermetic(m interface{ Run() int }) int {
	dir, cleanup := testenv.LazyDir()
	defer cleanup()
	DefaultDir = dir
	os.Setenv("FLEET_ARTIFACT", "off")
	// The user's own ended Claude login must not hold a test's spawns (ADR-353).
	os.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test")
	return testenv.Main(m)
}

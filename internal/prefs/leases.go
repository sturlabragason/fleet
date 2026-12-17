package prefs

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

// Leases is the [leases] section: declared file leases (ADR-348).
type Leases struct {
	// Enabled turns `fleet lease`, the lease lines in `fleet touching` and
	// `fleet lease check` on. Off by default.
	Enabled bool
	// Warn makes `fleet lease check` print a commit that touches another
	// worktree's leased file and let it through (guard = "warn"); the
	// default, guard = "refuse", stops it.
	Warn bool
}

// LoadLeases reads [leases] from the config file; a missing file or section
// is off.
func LoadLeases() (Leases, error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return Leases{}, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["leases"]
	var l Leases
	l.Enabled, _ = conf.Bool(sec, "enabled")
	switch g := strings.TrimSpace(conf.Str(sec, "guard")); g {
	case "", "refuse":
	case "warn":
		l.Warn = true
	default:
		return l, fmt.Errorf("%s: [leases] guard %q: want \"refuse\" or \"warn\"", path, g)
	}
	return l, nil
}

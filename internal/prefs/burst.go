package prefs

import (
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/conf"
)

// DefaultAutoBurstGap is [defaults] auto_burst_gap: the quiet time that
// ends one burst and before activity starts the next (ADR-271).
const DefaultAutoBurstGap = 30 * time.Minute

// LoadAutoBurst reads [defaults] auto_burst (on unless false) and
// auto_burst_gap. It is read on each watcher pass, so an edit applies
// without a restart; a missing file is the default.
func LoadAutoBurst() (on bool, gap time.Duration, err error) {
	on, gap = true, DefaultAutoBurstGap
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return on, gap, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["defaults"]
	if v, ok := conf.Bool(sec, "auto_burst"); ok {
		on = v
	}
	if v, ok := conf.Dur(sec, "auto_burst_gap"); ok && v > 0 {
		gap = v
	}
	return on, gap, nil
}

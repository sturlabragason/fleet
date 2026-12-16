package main

import (
	"context"

	"github.com/sturlabragason/fleet/internal/recall"
)

func cassHealthNow() string { return recall.Health(context.Background()) }

// checkCass warns when cass reports an unhealthy or unready index: every
// session search then gets slow and heavy (fan-hunt, 16 Dec 2026). ok is
// false when it is fine, cass is missing, or health is not checked.
func checkCass(health func() string) (doctorCheck, bool) {
	if health == nil {
		return doctorCheck{}, false
	}
	bad := health()
	if bad == "" {
		return doctorCheck{}, false
	}
	return doctorCheck{Name: "cass index", Level: levelWarn, Detail: bad + "; session search may be slow",
		Fix: "run `cass index` once off hours, on AC power, then `cass status`"}, true
}

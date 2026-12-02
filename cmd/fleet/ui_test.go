package main

import (
	"testing"
)

// fleet up unbinds the drags that move panes out of the wall order.
// Outside the fleet server there is no wall, so the refresh-driven apply must
// be a silent no-op rather than an error (and a log line) every second.
func TestApplyWallDisabledIsANoop(t *testing.T) {
	b := &backend{enabled: false} // no wall client at all: must not be touched
	if err := b.ApplyWall(); err != nil {
		t.Errorf("disabled wall returned %v", err)
	}
}

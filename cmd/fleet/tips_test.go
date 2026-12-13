package main

import "testing"

// Hook and side-pane runs are not the user's use; up --monitors is the
// two-monitor feature (ADR-335).
func TestUseNameSkipsAutoRuns(t *testing.T) {
	for _, c := range []struct {
		args []string
		auto bool
		name string
	}{
		{[]string{"wall", "refresh", "--notify"}, true, "wall"},
		{[]string{"sidepane", "run", "panels"}, true, "sidepane"},
		{[]string{"sidepane", "open", "panels"}, false, "sidepane"},
		{[]string{"up", "--monitors", "2"}, false, "up+monitors"},
		{[]string{"up"}, false, "up"},
	} {
		if got := autoRun(c.args[0], c.args[1:]); got != c.auto {
			t.Errorf("autoRun(%v) = %v", c.args, got)
		}
		if got := useName(c.args[0], c.args[1:]); got != c.name {
			t.Errorf("useName(%v) = %q, want %q", c.args, got, c.name)
		}
	}
}

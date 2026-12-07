package main

import (
	"testing"

	"github.com/sturlabragason/fleet/internal/theme"
)

func TestThemeName(t *testing.T) {
	t.Parallel()
	names := theme.Names()
	for _, c := range []struct {
		arg, want string
		ok        bool
	}{
		{"1", names[0], true},
		{"Aura", "aura", true},
		{"0", "", false},
		{"999", "", false},
		{"bogus", "", false},
	} {
		got, err := themeName(c.arg)
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("themeName(%q) = %q, %v; want %q, ok %v", c.arg, got, err, c.want, c.ok)
		}
	}
}

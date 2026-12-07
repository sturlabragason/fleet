package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLingerOff(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "linger")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "on"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, dir, user string
		want            bool
	}{
		{"linger file present", dir, "on", false},
		{"no linger file", dir, "off", true},
		{"no linger dir: not systemd-logind", filepath.Join(dir, "missing"), "off", false},
		{"no user name", dir, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lingerOff(c.dir, c.user); got != c.want {
				t.Fatalf("lingerOff(%q, %q) = %v, want %v", c.dir, c.user, got, c.want)
			}
		})
	}
}

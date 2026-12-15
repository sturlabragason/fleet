package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/ui"
)

func TestCmdUIStyle(t *testing.T) {
	t.Setenv("FLEET_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	cases := []struct {
		args []string
		want ui.Style
		bad  bool
	}{
		{args: []string{"ghost"}, want: ui.Style{Ghost: true, Motion: true, Cards: true, Boot: true}},
		{args: []string{"motion", "off"}, want: ui.Style{Ghost: true, Cards: true, Boot: true}},
		{args: []string{"cards", "off"}, want: ui.Style{Ghost: true, Boot: true}},
		{args: []string{"classic"}, want: ui.Style{Boot: true}},
		{args: []string{"boot", "maybe"}, bad: true},
		{args: []string{"neon"}, bad: true},
	}
	for _, tc := range cases {
		var out bytes.Buffer
		err := cmdUIStyle(&out, tc.args)
		if tc.bad {
			if err == nil {
				t.Errorf("%v: want an error", tc.args)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		p, err := prefs.Load()
		if err != nil {
			t.Fatal(err)
		}
		if got := uiStyle(p); got != tc.want {
			t.Errorf("%v: style %+v, want %+v", tc.args, got, tc.want)
		}
	}
}

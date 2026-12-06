package mcp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fleet_wall's errand ops run only its own ops and the allowed [do.<name>] ones, with
// the argument checked, and never a refused config op (ADR-263).
func TestDoOps(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(cfg, []byte("[do.p]\nfleet = [\"wall\", \"preset\", \"{arg}\"]\n\n[do.bad]\nfleet = [\"exec\", \"rm\"]\n\n[do.pub]\nfleet = [\"deck\", \"publish\"]\n\n[do.verb]\nfleet = [\"present\", \"{arg}\"]\n\n[do.wv]\nfleet = [\"wall\", \"{arg}\"]\n\n[do.w]\nfleet = [\"watch\"]\n"), 0o644)
	for _, c := range []struct {
		args map[string]any
		argv []string // nil: refused, nothing runs
		msg  string   // part of the reply
	}{
		{map[string]any{"action": "open", "arg": "https://x.example/p"}, []string{"browser-guard", "xdg-open", "https://x.example/p"}, "opened"},
		{map[string]any{"action": "open", "arg": "file:///etc/passwd"}, nil, "not an http(s) URL"},
		{map[string]any{"action": "open"}, nil, "needs arg"},
		{map[string]any{"action": "layout", "arg": "x"}, nil, "takes no arg"},
		{map[string]any{"action": "layout"}, []string{"wall", "apply"}, "ran fleet wall apply"},
		{map[string]any{"action": "layout", "op": "p"}, nil, "takes no op"},
		{map[string]any{"action": "run", "op": "p", "arg": "4"}, []string{"wall", "preset", "4"}, ""},
		{map[string]any{"action": "run", "op": "p", "arg": "-t"}, nil, "may not start with -"},
		{map[string]any{"action": "run", "op": "bad"}, nil, "unknown op"},
		{map[string]any{"action": "run", "op": "pub"}, nil, "unknown op"},
		{map[string]any{"action": "run", "op": "verb", "arg": "off"}, nil, "unknown op"},
		{map[string]any{"action": "run", "op": "wv", "arg": "attach"}, nil, "unknown op"},
		{map[string]any{"action": "run", "op": "w"}, nil, "unknown op"},
		{map[string]any{"action": "timer", "arg": "start acme  5 min ago"}, []string{"timer", "start", "acme", "5", "min", "ago"}, ""},
		{map[string]any{"action": "timer"}, nil, "needs arg"},
		{map[string]any{"action": "ops"}, nil, "p <arg>: fleet wall preset {arg} (config.toml)"},
	} {
		s, runs := cliServer(t, "", 0)
		t.Setenv("FLEET_CONFIG", cfg)
		msg, isErr := callText(t, s, "fleet_wall", c.args)
		var got []string
		if len(*runs) == 1 {
			got = (*runs)[0].argv
		}
		if !reflect.DeepEqual(got, c.argv) || isErr != (c.argv == nil && c.args["action"] != "ops") || !strings.Contains(msg, c.msg) {
			t.Errorf("%v: ran %v err %v %q, want %v %q", c.args, got, isErr, msg, c.argv, c.msg)
		}
	}
}

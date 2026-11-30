package main

import (
	"os"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// [admiral] driver = "acp" runs a copilot admiral under `fleet acp-host`
// with the same lean flags and its boot prompt in the host's prompt file;
// a profile that can't (claude) and the default stay on tmux (ADR-227).
func TestAdmiralLaunchDriver(t *testing.T) {
	for _, c := range []struct {
		name, conf, prof, resume, driver string
		has, lacks                       []string
	}{
		{name: "default copilot", prof: "copilot",
			has: []string{"--mode interactive", "--session-id", "-i "}, lacks: []string{"acp-host"}},
		{name: "acp copilot", conf: "[admiral]\ndriver = \"acp\"\n", prof: "copilot", driver: board.DriverACP,
			has:   []string{"acp-host admiral ", "--admiral", "--prompt-file", "-- copilot", "--acp", "--disable-builtin-mcps", "--available-tools fleet"},
			lacks: []string{"--session-id", "-i ", "--mode interactive"}},
		{name: "acp copilot resume", conf: "[admiral]\ndriver = \"acp\"\n", prof: "copilot", resume: "S9", driver: board.DriverACP,
			has: []string{"acp-host admiral ", "--session S9"}, lacks: []string{"--resume"}},
		{name: "acp claude stays tmux", conf: "[admiral]\ndriver = \"acp\"\n", prof: "claude",
			has: []string{"--mcp-config"}, lacks: []string{"acp-host"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := testFleet(t)
			if c.conf != "" {
				os.WriteFile(os.Getenv("FLEET_CONFIG"), []byte(c.conf), 0o644)
				p, err := prefs.Load()
				if err != nil {
					t.Fatal(err)
				}
				f.Prefs = p
			}
			sl, err := admiralLaunchOf(f, supervisor.Main, c.prof, c.resume, supervisor.BootPrompt)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range c.has {
				if !strings.Contains(sl.Cmd, h) {
					t.Errorf("cmd lacks %q: %s", h, sl.Cmd)
				}
			}
			for _, l := range c.lacks {
				if strings.Contains(sl.Cmd, l) {
					t.Errorf("cmd has %q: %s", l, sl.Cmd)
				}
			}
			if sl.Driver != c.driver || sl.Paste != "" {
				t.Errorf("driver %q paste %q, want %q and no paste", sl.Driver, sl.Paste, c.driver)
			}
			if c.driver != "" && sl.ID != c.resume {
				t.Errorf("acp id %q, want %q: the agent picks a new session's id", sl.ID, c.resume)
			}
		})
	}
}

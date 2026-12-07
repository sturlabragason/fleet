package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

func init() {
	// The test profiles never look "ready": don't wait 15 s to paste the boot prompt.
	bootPasteTimeout = 200 * time.Millisecond
}

func TestResolveAdmiralProfile(t *testing.T) {
	t.Parallel()
	ps := map[string]tools.Profile{"copilot": {}, "claude-personal": {}, "fake": {}}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	none := env(nil)
	cases := []struct {
		name, explicit    string
		env               map[string]string
		persisted, config string
		want              string
		warns             int
	}{
		{"default", "", nil, "", "", "copilot", 0},
		{"flag wins", "fake", map[string]string{"FLEET_ADMIRAL_PROFILE": "claude-personal"}, "copilot", "copilot", "fake", 0},
		{"admiral env", "", map[string]string{"FLEET_ADMIRAL_PROFILE": "claude-personal", "FLEET_SUPERVISOR_PROFILE": "fake"}, "", "", "claude-personal", 0},
		{"supervisor env", "", map[string]string{"FLEET_SUPERVISOR_PROFILE": "fake"}, "claude-personal", "", "fake", 0},
		{"last choice over config", "", nil, "claude-personal", "fake", "claude-personal", 0},
		{"config", "", nil, "", "fake", "fake", 0},
		{"unknown skipped", "", map[string]string{"FLEET_ADMIRAL_PROFILE": "gone"}, "old", "fake", "fake", 2},
	}
	for _, c := range cases {
		e := none
		if c.env != nil {
			e = env(c.env)
		}
		got, warns, err := resolveAdmiralProfile(c.explicit, ps, e, c.persisted, c.config)
		if err != nil || got != c.want || len(warns) != c.warns {
			t.Errorf("%s: got %q warns %v err %v", c.name, got, warns, err)
		}
	}
	if _, _, err := resolveAdmiralProfile("nope", ps, none, "", ""); err == nil || !strings.Contains(err.Error(), `no profile "nope"`) {
		t.Errorf("unknown flag: %v", err)
	}
}

func TestTopLevelProfile(t *testing.T) {
	for _, c := range []struct {
		in, want []string
		err      bool
	}{
		{[]string{"ls"}, []string{"ls"}, false},
		{[]string{"--admiral-profile", "claude"}, []string{"up", "--admiral-profile", "claude"}, false},
		{[]string{"--admiral-profile=claude", "up", "--no-attach"}, []string{"up", "--admiral-profile", "claude", "--no-attach"}, false},
		{[]string{"--supervisor-profile", "x", "up"}, []string{"up", "--supervisor-profile", "x"}, false},
		{[]string{"--admiral-profile", "claude", "ls"}, nil, true},
		{[]string{"--admiral-profile"}, nil, true},
	} {
		got, err := topLevelProfile(c.in)
		if (err != nil) != c.err || (!c.err && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%v: got %v err %v", c.in, got, err)
		}
	}
	na, prof, _, err := parseUpArgs([]string{"--admiral-profile", "claude", "--no-attach"})
	if err != nil || !na || prof != "claude" {
		t.Errorf("up flags: %v %q %v", na, prof, err)
	}
	if na, prof, _, err := parseUpArgs([]string{"--no-attach"}); err != nil || !na || prof != "" {
		t.Errorf("--no-attach alone: %v %q %v", na, prof, err)
	}
	if _, prof, _, _ := parseUpArgs([]string{"--supervisor-profile", "x"}); prof != "x" {
		t.Errorf("deprecated alias: %q", prof)
	}
	if _, _, mo, err := parseUpArgs([]string{"--monitors", "2"}); err != nil || mo != 2 {
		t.Errorf("--monitors 2: %d %v", mo, err)
	}
	for _, bad := range []string{"3", "-1"} {
		if _, _, _, err := parseUpArgs([]string{"--monitors", bad}); err == nil {
			t.Errorf("--monitors %s: want an error", bad)
		}
	}
}

func TestAdmiralMCPArgs(t *testing.T) {
	t.Parallel()
	got := admiralMCPArgsOf(tools.Profile{Patterns: "claude"}, "/opt/fleet", "", supervisor.Main)
	want := []string{"--mcp-config", `{"mcpServers":{"fleet":{"args":["mcp","--admiral","main"],"command":"/opt/fleet","type":"stdio"}}}`, "--strict-mcp-config", "--tools", "", "--allowedTools=mcp__fleet"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("claude: %v", got)
	}
	if got := admiralMCPArgsOf(tools.Profile{Patterns: "copilot"}, "x", "", supervisor.Main); !reflect.DeepEqual(got, supervisorMCPArgs(tools.Profile{Patterns: "copilot"})) {
		t.Errorf("copilot: %v", got)
	}
	if got := admiralMCPArgsOf(tools.Profile{Patterns: "agy"}, "x", "", supervisor.Main); got != nil {
		t.Errorf("agy: %v", got)
	}
}

func TestPickModel(t *testing.T) {
	m := newPick([]string{"claude-personal", "copilot", "claude"}, "copilot")
	if m.cur != 1 {
		t.Fatalf("cursor must start on the active row: %d", m.cur)
	}
	v := ansi.Strip(m.View().Content) // Bubble Tea, not the model, drops colours a terminal can't show
	if !strings.Contains(v, "❯ 2  copilot") || !strings.Contains(v, "● now · restart") || !strings.Contains(v, "new chat") || !strings.Contains(v, "⏎ switch · esc cancel") {
		t.Errorf("view:\n%s", v)
	}
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil || m.chosen != "claude" {
		t.Errorf("enter: %q", m.chosen)
	}
	m = newPick([]string{"a", "b"}, "a")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: '2', Text: "2"}); cmd == nil || m.chosen != "b" {
		t.Errorf("digit: %q", m.chosen)
	}
	m = newPick([]string{"a", "b"}, "a")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc}); cmd == nil || m.chosen != "" {
		t.Errorf("esc: %q", m.chosen)
	}
	ps := map[string]tools.Profile{"copilot": {Patterns: "copilot"}, "claude": {Patterns: "claude"}, "agy": {Patterns: "agy"}}
	if got := pickable(ps); !reflect.DeepEqual(got, []string{"claude", "copilot"}) {
		t.Errorf("pickable %v", got)
	}
	a := pickPopupArgsOf(&fleet.Fleet{Exe: "/opt/my fleet", Profiles: ps}, supervisor.Main)
	if want := tmuxCmdString([]string{"display-popup", "-E", "-b", "rounded", "-w", fitW(44), "-h", fitH(6), "-T", " admiral profile ", "'/opt/my fleet' admiral profile --pick"}); a[2] != want {
		t.Errorf("popup %q", a)
	}
	if got := swapShell("/opt/my fleet", "x'y"); got != `'/opt/my fleet' admiral profile 'x'\''y' >/dev/null 2>&1 || true` {
		t.Errorf("swapShell %q", got)
	}
}

// fleet admiral profile with no name lists the profiles, the active marked.
func TestProfileList(t *testing.T) {
	f, _ := admiralFleet(t)
	got := profileList(f, "res")
	if !strings.HasPrefix(got, "admiral profile: res\n") || !strings.Contains(got, "\n* res\n") || !strings.Contains(got, "\n  fake\n") {
		t.Errorf("%s", got)
	}
}

func TestAdmiralMCPConfigCarriesName(t *testing.T) {
	t.Parallel()
	got := admiralMCPArgsOf(tools.Profile{Patterns: "claude"}, "/opt/fleet", "", "print")
	if len(got) < 2 || !strings.Contains(got[1], `"args":["mcp","--admiral","print"]`) {
		t.Errorf("claude: %v", got)
	}
	home := t.TempDir()
	got = admiralMCPArgsOf(tools.Profile{Patterns: "copilot"}, "/opt/fleet", home, "print")
	path, err := writeAdmiralMCP(home, "/opt/fleet", "print")
	if err != nil || path != filepath.Join(home, "admirals", "print", ".mcp.json") {
		t.Fatalf("write: %q %v", path, err)
	}
	if strings.Contains(strings.Join(got, " "), "--additional-mcp-config") {
		t.Fatalf("copilot args layer a second fleet server: %v", got)
	}
	b, err := os.ReadFile(path)
	if err != nil || !regexp.MustCompile(`"--admiral",\s*"print"`).Match(b) || !strings.Contains(string(b), `"deferTools": "never"`) {
		t.Errorf("copilot config: %s %v", b, err)
	}
}

// A profile with its own patterns and family = "claude" gets Claude's
// admiral wiring (ADR-126).
func TestAdmiralMCPArgsByFamily(t *testing.T) {
	t.Parallel()
	p := tools.Profile{Patterns: "mytool", FamilyKey: tools.FamilyClaude}
	if got := admiralMCPArgsOf(p, "/opt/fleet", "", "main"); len(got) < 1 || got[0] != "--mcp-config" || !mcpCapable(p) {
		t.Errorf("family claude: %v", got)
	}
	if p := (tools.Profile{Patterns: "claude", FamilyKey: tools.FamilyVibe}); admiralMCPArgsOf(p, "/opt/fleet", "", "main") != nil || mcpCapable(p) {
		t.Errorf("family vibe with claude patterns got admiral MCP")
	}
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/mcp"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/supervisor"

	"github.com/sturlabragason/fleet/internal/tools"
)

func TestSupervisorMCPArgs(t *testing.T) {
	t.Parallel()
	got := supervisorMCPArgs(tools.Profile{Patterns: "copilot"})
	// task_complete must stay available: autopilot nudges until it is called,
	// and an admiral without it parks in fleet_wait (ADR-311).
	want := []string{"--no-custom-instructions", "--allow-all-mcp-server-instructions", "--available-tools", "fleet", "task_complete", "--allow-tool", "fleet", "--disable-builtin-mcps"}
	if !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("copilot: %v", got)
	}
	if got := supervisorMCPArgs(tools.Profile{Patterns: "claude"}); got != nil {
		t.Fatalf("claude should get no copilot flags: %v", got)
	}
}

func TestDisableUserMCPArgs(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "mcp-config.json")
	os.WriteFile(p, []byte(`{"mcpServers":{"zeta":{},"fleet":{},"alpha":{}}}`), 0o600)
	want := []string{"--disable-mcp-server", "alpha", "--disable-mcp-server", "zeta"}
	if got := disableUserMCPArgs(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := disableUserMCPArgs(filepath.Join(t.TempDir(), "missing.json")); got != nil {
		t.Fatalf("missing file: %v", got)
	}
}

// The boot prompt rides on prompt_args: copilot still ends with -i <boot>
// after the lean flags, claude gets it as the last positional argument.
func TestAdmiralLaunchBootPrompt(t *testing.T) {
	f := testFleet(t)
	sl, err := supervisorCmd(f, "copilot", supervisor.BootPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sl.Cmd, "--disable-builtin-mcps") || !strings.HasSuffix(sl.Cmd, "-i "+strings.ReplaceAll(tools.Quote(supervisor.BootPrompt), "'", `'\''`)+"'") || sl.Paste != "" {
		t.Errorf("copilot: %s (paste %q)", sl.Cmd, sl.Paste)
	}
	if i, j := strings.Index(sl.Cmd, "--disable-builtin-mcps"), strings.Index(sl.Cmd, " -i "); j < i {
		t.Errorf("-i must come after the lean flags: %s", sl.Cmd)
	}
	sl, _ = supervisorCmd(f, "claude", supervisor.BootPrompt)
	if !strings.Contains(sl.Cmd, "--mcp-config") || !strings.Contains(sl.Cmd, "rules.md "+strings.ReplaceAll(tools.Quote(supervisor.BootPrompt), "'", `'\''`)) {
		t.Errorf("claude: %s", sl.Cmd)
	}
	sl, _ = supervisorCmd(f, "fake", supervisor.BootPrompt)
	if strings.Contains(sl.Cmd, "fleet_brief") || sl.Paste != supervisor.BootPrompt {
		t.Errorf("no prompt_args: paste instead: %s %q", sl.Cmd, sl.Paste)
	}
	sl, _ = admiralLaunchOf(f, supervisor.Main, "copilot", "sess-9", "")
	if !strings.Contains(sl.Cmd, "--resume sess-9") || strings.Contains(sl.Cmd, "--session-id") || sl.ID != "sess-9" {
		t.Errorf("resume: %s", sl.Cmd)
	}
}

// The admiral runs Opus by default (ADR-100): copilot and claude pin their
// Opus model, and a profile whose args name another model runs that one
// (ADR-112).
func TestAdmiralRunsOpus(t *testing.T) {
	f := testFleet(t)
	for prof, want := range map[string]string{"copilot": "--model " + tools.CopilotClaudeModel, "claude": "--model " + tools.ClaudeModel} {
		sl, err := supervisorCmd(f, prof, "")
		if err != nil || !strings.Contains(sl.Cmd, want+" ") {
			t.Errorf("%s: %s %v, want %q", prof, sl.Cmd, err, want)
		}
	}
	p := f.Profiles["claude"]
	p.Args = []string{"--model", "sonnet"}
	f.Profiles["claude-sonnet"] = p
	if sl, err := supervisorCmd(f, "claude-sonnet", ""); err != nil || !strings.Contains(sl.Cmd, "--model sonnet") || strings.Contains(sl.Cmd, "--model "+tools.ClaudeModel+" ") {
		t.Errorf("sonnet admiral: %s %v", sl.Cmd, err)
	}
}

// fleet up refuses an admiral profile whose command is not on PATH rather
// than start a pane that dies with exit 127 (fleet#23).
func TestAdmiralLaunchNeedsCommand(t *testing.T) {
	f := testFleet(t)
	f.LookCmd = func(string) error { return errors.New("missing") }
	if _, err := supervisorCmd(f, "copilot", ""); err == nil || err.Error() != "profile copilot: copilot not found on PATH" {
		t.Errorf("copilot missing: %v", err)
	}
}

// A copilot admiral starts interactive, new or resumed; a profile with no
// interactive mode (claude) gets no mode flag (ADR-70).
func TestAdmiralStartsInteractive(t *testing.T) {
	f := testFleet(t)
	for _, resume := range []string{"", "sess-9"} {
		sl, _ := admiralLaunchOf(f, supervisor.Main, "copilot", resume, "")
		if !strings.Contains(sl.Cmd, "--mode interactive") || strings.Contains(sl.Cmd, "--autopilot") {
			t.Errorf("copilot (resume %q): %s", resume, sl.Cmd)
		}
	}
	if sl, _ := supervisorCmd(f, "claude", ""); strings.Contains(sl.Cmd, " --mode ") || strings.Contains(sl.Cmd, "--permission-mode") {
		t.Errorf("claude has no interactive mode: %s", sl.Cmd)
	}
}

// A non-main copilot admiral starts in its own dir, whose .mcp.json is its
// only fleet server; main keeps the shared dir.
func TestCopilotAdmiralStartsInOwnDir(t *testing.T) {
	f, _ := admiralFleet(t)
	f.Profiles["cp"] = tools.Profile{Command: "sh", Args: []string{"-c", "sleep 305"}, Patterns: "copilot"}
	sl, err := admiralLaunchOf(f, "print", "cp", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := supervisor.DirOf(f.Home, "print"); sl.Dir != want {
		t.Errorf("print dir %q, want %q", sl.Dir, want)
	}
	if _, err := os.Stat(filepath.Join(sl.Dir, ".mcp.json")); err != nil {
		t.Errorf("no .mcp.json in the admiral's dir: %v", err)
	}
	m, err := admiralLaunchOf(f, supervisor.Main, "cp", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Dir == sl.Dir {
		t.Errorf("main moved into print's dir %q", m.Dir)
	}
}

// Every admiral gets the whole rules and the same fleet tools whatever its
// profile (ADR-86): claude cuts MCP server instructions at about 4 KB, so a
// claude admiral (main or one from fleet admiral add, e.g. personal) reads
// them from a system prompt file, its server only points there, tool search
// is off so the fleet tools load up front, and only fleet is connected.
func TestClaudeAdmiralGetsWholeRules(t *testing.T) {
	f := testFleet(t)
	for _, adm := range []string{supervisor.Main, "personal"} {
		sl, err := admiralLaunchOf(f, adm, "claude", "", "")
		if err != nil {
			t.Fatal(err)
		}
		path := admiralRulesPath(f.Home, adm)
		b, err := os.ReadFile(path)
		if err != nil || string(b) != mcp.Instructions {
			t.Fatalf("%s: rules file %s: %v", adm, path, err)
		}
		for _, want := range []string{"--append-system-prompt-file " + path, "--strict-mcp-config", `--tools '\'''\'' --allowedTools=mcp__fleet`, `"--rules-in-prompt"`, `"--admiral","` + adm + `"`} {
			if !strings.Contains(sl.Cmd, want) {
				t.Errorf("%s: no %s in %s", adm, want, sl.Cmd)
			}
		}
		for _, e := range claudeAdmiralEnv {
			if !slices.Contains(sl.Env, e) {
				t.Errorf("%s: env %v lacks %s", adm, sl.Env, e)
			}
		}
	}
	sl, err := admiralLaunchOf(f, supervisor.Main, "copilot", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sl.Cmd, "rules-in-prompt") || !strings.Contains(sl.Cmd, "--allow-all-mcp-server-instructions") {
		t.Errorf("copilot reads the rules from its MCP server: %s", sl.Cmd)
	}
}

// The main admiral starts in its own dir under fleet home, not in the repo
// checkout: Copilot puts the cwd's git state in its prompt, so every merge
// there broke the admiral's prompt cache (ADR-93). FLEET_ADMIRAL_DIR still
// wins.
func TestMainAdmiralStartsOutsideTheCheckout(t *testing.T) {
	f := testFleet(t)
	t.Setenv("FLEET_ADMIRAL_DIR", "")
	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, "supervisor"), 0o755)
	f.Exe = filepath.Join(repo, "bin", "fleet")
	want := supervisor.DirOf(f.Home, supervisor.Main)
	for _, prof := range []string{"copilot", "claude"} {
		sl, err := admiralLaunchOf(f, supervisor.Main, prof, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if sl.Dir != want {
			t.Errorf("%s: main admiral dir %q, want %q", prof, sl.Dir, want)
		}
	}
	b, err := os.ReadFile(filepath.Join(want, ".mcp.json"))
	if err != nil || !strings.Contains(string(b), `"--admiral",`) || !strings.Contains(string(b), `"main"`) {
		t.Errorf("main copilot admiral's .mcp.json: %v %s", err, b)
	}
	own := t.TempDir()
	t.Setenv("FLEET_ADMIRAL_DIR", own)
	if sl, _ := admiralLaunchOf(f, supervisor.Main, "copilot", "", ""); sl.Dir != own {
		t.Errorf("FLEET_ADMIRAL_DIR ignored: %q", sl.Dir)
	}
}

// Claude keeps its sessions per project dir, so a resume runs where the
// session started: the dir saved with it, or for a session saved before
// ADR-93 the old repo dir. Copilot resumes from anywhere.
func TestClaudeResumeKeepsItsDir(t *testing.T) {
	f := testFleet(t)
	t.Setenv("FLEET_ADMIRAL_DIR", "")
	repo := t.TempDir()
	legacy := filepath.Join(repo, "supervisor")
	os.MkdirAll(legacy, 0o755)
	f.Exe = filepath.Join(repo, "bin", "fleet")
	neutral := supervisor.DirOf(f.Home, supervisor.Main)

	supervisor.Save(f.Home, supervisor.Session{SessionID: "old", Profile: "claude"})
	if sl, _ := admiralLaunchOf(f, supervisor.Main, "claude", "old", ""); sl.Dir != legacy {
		t.Errorf("pre-ADR-93 claude resume in %q, want %q", sl.Dir, legacy)
	}
	if sl, _ := admiralLaunchOf(f, supervisor.Main, "copilot", "old", ""); sl.Dir != neutral {
		t.Errorf("copilot resume in %q, want %q", sl.Dir, neutral)
	}
	saved := t.TempDir()
	supervisor.Save(f.Home, supervisor.Session{SessionID: "new", Profile: "claude", Dir: saved})
	if sl, _ := admiralLaunchOf(f, supervisor.Main, "claude", "new", ""); sl.Dir != saved {
		t.Errorf("claude resume in %q, want its saved dir %q", sl.Dir, saved)
	}
	if sl, _ := admiralLaunchOf(f, supervisor.Main, "claude", "", ""); sl.Dir != neutral {
		t.Errorf("fresh claude admiral in %q, want %q", sl.Dir, neutral)
	}
}

// A claude admiral asks for the one-hour prompt cache: its wakes are often
// more than five minutes apart (ADR-93).
func TestClaudeAdmiralAsksForHourCache(t *testing.T) {
	f := testFleet(t)
	sl, err := admiralLaunchOf(f, supervisor.Main, "claude", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sl.Env, "ENABLE_PROMPT_CACHING_1H=1") {
		t.Errorf("env %v lacks ENABLE_PROMPT_CACHING_1H=1", sl.Env)
	}
}

// [admiral] remote_control puts --remote-control on a claude admiral's own
// launch, new or resumed, and on no other tool's (ADR-309).
func TestAdmiralRemoteControl(t *testing.T) {
	f := testFleet(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[admiral]\nremote_control = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", cfg)
	pr, err := prefs.Load()
	if err != nil {
		t.Fatal(err)
	}
	f.Prefs = pr
	flag := tools.Quote("--remote-control=fleet admiral")
	for _, tc := range []struct {
		prof, resume string
		want         bool
	}{{"claude", "", true}, {"claude", "sess-9", true}, {"copilot", "", false}} {
		sl, err := admiralLaunchOf(f, supervisor.Main, tc.prof, tc.resume, supervisor.BootPrompt)
		if err != nil || strings.Contains(sl.Cmd, flag) != tc.want || strings.Contains(sl.Cmd, "--remote-control") != tc.want {
			t.Errorf("%s resume %q: %s %v, want flag %v", tc.prof, tc.resume, sl.Cmd, err, tc.want)
		}
	}
	if got := remoteControlName("print"); got != "fleet admiral print" {
		t.Errorf("other admiral named %q", got)
	}
	f.Prefs = nil
	if sl, _ := supervisorCmd(f, "claude", ""); strings.Contains(sl.Cmd, "--remote-control") {
		t.Errorf("off: %s", sl.Cmd)
	}
}

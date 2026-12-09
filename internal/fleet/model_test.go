package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// modelFleet is a fleet with the built-in profiles plus tools, under config
// (FLEET_CONFIG pinned to a temp file).
func modelFleet(t *testing.T, toolsTOML, config string) *Fleet {
	t.Helper()
	home := t.TempDir()
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte(toolsTOML), 0o644)
	cfg := filepath.Join(home, "config.toml")
	os.WriteFile(cfg, []byte(config), 0o644)
	t.Setenv("FLEET_CONFIG", cfg)
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// ADR-100, ADR-112: a named model is any id, a profile that names a model
// runs it, a profile with a model flag and no model is pinned to its
// default_model (Opus for the built-ins), and a tool with no model flag
// keeps its own default and refuses a named one.
func TestPickModel(t *testing.T) {
	cases := []struct {
		name, tools, config, profile, named, want string
		refused                                   bool
	}{
		{"claude keeps its opus", "", "", "claude", "", tools.ClaudeModel, false},
		{"claude-copilot keeps its opus", "", "", "claude-copilot", "", tools.CopilotClaudeModel, false},
		{"copilot pinned to opus", "", "", "copilot", "", tools.CopilotClaudeModel, false},
		{"user copilot profile pinned", "[cp-work]\ncommand = \"copilot\"\n", "", "cp-work", "", tools.CopilotClaudeModel, false},
		{"named opus", "", "", "claude", "claude-opus-4.8", "claude-opus-4.8", false},
		{"named sonnet", "", "", "claude", "sonnet", "sonnet", false},
		{"named gpt on copilot", "", "", "copilot", "gpt-x", "gpt-x", false},
		{"named gemini on agy", "", "", "agy", "gemini-x-low", "gemini-x-low", false},
		{"agy keeps its own default", "", "", "agy", "", "", false},
		{"no model flag", "", "", "vibe", "", "", false},
		{"no model flag refuses a named one", "", "", "vibe", "opus", "", true},
		{"profile names sonnet", "[cheap]\ncommand = \"claude\"\nargs = [\"--model\", \"sonnet\"]\n", "", "cheap", "", "sonnet", false},
		{"extra_args pin opus", "", "[profile.copilot]\nextra_args = [\"--model\", \"claude-opus-4.8\"]\n", "copilot", "", "claude-opus-4.8", false},
		{"extra_args pin gpt", "", "[profile.copilot]\nextra_args = [\"--model=gpt-x\"]\n", "copilot", "", "gpt-x", false},
		{"extra_args fusion is auto", "", "[profile.copilot]\nextra_args = [\"--model\", \"fusion\"]\n", "copilot", "", "auto", false},
		{"named fusion is auto", "", "", "copilot", "fusion", "auto", false},
		{"default_model fusion is auto", "", "[profile.copilot]\ndefault_model = \"fusion\"\n", "copilot", "", "auto", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := modelFleet(t, c.tools, c.config)
			got, err := f.pickModel(c.profile, f.Profiles[c.profile], c.named)
			if (err != nil) != c.refused || got != c.want {
				t.Errorf("pickModel = %q, %v; want %q, refused %v", got, err, c.want, c.refused)
			}
		})
	}
}

// Every effort and a leader launch the same default model; the pinned model
// replaces none the profile names, is recorded on the board, shown in the
// spawn label and comes back on wake. A named non-Opus model runs and is
// kept across park and wake (ADR-112); a model for a profile with no model
// flag is refused before anything starts.
func TestSpawnModelEveryEffort(t *testing.T) {
	f, _ := parkFleet(t, "[defaults]\nmax_working = 0\n")
	os.WriteFile(filepath.Join(f.Home, "tools.toml"), []byte(`[mdl]
command = "sh"
args = ["-c", "echo argv=$*; echo '\u2714 Done'; cat", "sh"]
model_args = ["--model", "{model}"]
default_model = "big-opus"
launch_id = ["started"]
resume = ["resumed"]
patterns = "fake"
[own]
command = "sh"
args = ["-c", "echo argv=$*; cat", "sh", "--model", "opus-own"]
model_args = ["--model", "{model}"]
default_model = "big-opus"
patterns = "fake"
`), 0o644)
	ps, err := tools.Load(f.Home)
	if err != nil {
		t.Fatal(err)
	}
	f.Profiles = ps
	for i, o := range []SpawnOpts{{Effort: "light"}, {Effort: "standard"}, {Effort: "pro"}, {Role: Role{Leader: true}}} {
		name := fmt.Sprintf("m%d", i)
		if _, err := f.SpawnWith(o, name, "mdl", f.Home, ""); err != nil {
			t.Fatal(err)
		}
		waitFor(t, f, name, "argv=--model big-opus started")
	}
	if got := f.SpawnLabel(f.Store.Load().Agents["m0"]); got != "mdl, model big-opus" {
		t.Errorf("label %q", got)
	}
	setState(t, f, "m0", "idle", time.Now())
	if err := f.Park("m0", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Wake("m0", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, f, "m0", "argv=--model big-opus resumed")
	if _, err := f.SpawnWith(SpawnOpts{Effort: "light", Model: "claude-opus-4.8"}, "n1", "own", f.Home, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, f, "n1", "argv=--model claude-opus-4.8")
	if _, err := f.SpawnWith(SpawnOpts{Effort: "light"}, "n2", "own", f.Home, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, f, "n2", "argv=--model opus-own")
	if _, err := f.SpawnWith(SpawnOpts{Effort: "light", Model: "sonnet"}, "n3", "mdl", f.Home, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, f, "n3", "argv=--model sonnet started")
	setState(t, f, "n3", "idle", time.Now())
	if err := f.Park("n3", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Wake("n3", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, f, "n3", "argv=--model sonnet resumed")
	if _, err := f.SpawnWith(SpawnOpts{Effort: "light", Model: "sonnet"}, "n4", "fake", f.Home, ""); err == nil || !strings.Contains(err.Error(), "no model flag") {
		t.Fatalf("a model for a profile with no model flag: %v", err)
	}
	if _, ok := f.Store.Load().Agents["n4"]; ok {
		t.Error("a refused model still put the agent on the board")
	}
}

// A queued agent keeps the model its spawn named for the drain.
func TestQueuedAgentKeepsModel(t *testing.T) {
	f, _ := argvFleet(t, "[defaults]\nmax_working = 1\n")
	f.Profiles["pm"] = tools.Profile{Name: "pm", Command: "sh", Args: []string{"-c", "cat"}, Patterns: "fake",
		ModelArgs: []string{"--model", "{model}"}, DefaultModel: "opus"}
	if _, err := f.Spawn("q1", "pa", t.TempDir(), "first"); err != nil {
		t.Fatal(err)
	}
	q, err := f.SpawnWith(SpawnOpts{Model: "claude-opus-4.8"}, "q2", "pm", t.TempDir(), "second")
	if err != nil {
		t.Fatal(err)
	}
	if q.Status != "queued" || q.Model != "claude-opus-4.8" || f.SpawnLabel(q) != "pm, model claude-opus-4.8" {
		t.Fatalf("queued entry: status %q model %q label %q", q.Status, q.Model, f.SpawnLabel(q))
	}
}

// ADR-112: a named model the tool lists runs, one it doesn't list is
// refused with the list before anything starts (Copilot would silently run
// its default), the probe runs with the model applied and is cached, and a
// tool that can't be asked gets the model unchecked.
func TestCheckModelAgainstTheToolsList(t *testing.T) {
	f, _ := argvFleet(t, "")
	f.Profiles["lm"] = tools.Profile{Name: "lm", Command: "sh", Args: []string{"-c", "cat"}, Patterns: "fake",
		ModelArgs: []string{"--model", "{model}"}, DefaultModel: "big-opus", ACP: []string{"--acp"}}
	probes := 0
	var probeErr error
	f.ModelProbe = func(profile string, p tools.Profile) (acp.Models, error) {
		probes++
		if probeErr != nil {
			return acp.Models{}, probeErr
		}
		cur := tools.ModelArg(p.Args)
		if cur != "big-opus" && cur != "gpt-x" {
			cur = "big-opus" // like copilot, an unknown id falls back
		}
		return acp.Models{Current: cur, Available: []acp.ModelInfo{{ModelID: "big-opus"}, {ModelID: "gpt-x"}}}, nil
	}
	if a, err := f.SpawnWith(SpawnOpts{Model: "gpt-x", Driver: "tmux"}, "g1", "lm", t.TempDir(), ""); err != nil || a.Model != "gpt-x" {
		t.Fatalf("listed model: %+v %v", a, err)
	}
	if _, err := f.SpawnWith(SpawnOpts{Model: "gpt-x", Driver: "tmux"}, "g2", "lm", t.TempDir(), ""); err != nil || probes != 1 {
		t.Fatalf("second spawn: %v, probes %d (want the cached answer)", err, probes)
	}
	_, err := f.SpawnWith(SpawnOpts{Model: "gpt-typo", Driver: "tmux"}, "g3", "lm", t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "big-opus, gpt-x") {
		t.Fatalf("unlisted model: %v", err)
	}
	if _, ok := f.Store.Load().Agents["g3"]; ok {
		t.Error("a refused model still put the agent on the board")
	}
	probeErr = ErrNoDiscovery
	if _, err := f.SpawnWith(SpawnOpts{Model: "other", Driver: "tmux"}, "g4", "lm", t.TempDir(), ""); err != nil {
		t.Fatalf("unaskable tool: %v", err)
	}
	pm, err := f.ProfileModels("vibe")
	if err != nil || pm.Selectable || pm.Listed || !strings.Contains(pm.Note, "no model flag") {
		t.Errorf("vibe: %+v %v", pm, err)
	}
	probeErr = nil
	pm, err = f.ProfileModels("lm")
	if err != nil || !pm.Selectable || !pm.Listed || pm.Default != "big-opus" || len(pm.Models) != 2 {
		t.Errorf("lm: %+v %v", pm, err)
	}
}

// ADR-157: model_family picks the newest listed id of that family by
// version number; other families and variants are ignored, and with
// nothing to pick the pinned default_model stays.
func TestNewestOfFamily(t *testing.T) {
	tests := []struct {
		name string
		ids  []string
		want string
	}{
		{"newest by number, not text", []string{"claude-opus-4.9", "claude-opus-5.10", "claude-opus-5.5"}, "claude-opus-5.10"},
		{"more parts is newer", []string{"claude-opus-5", "claude-opus-5.1"}, "claude-opus-5.1"},
		{"other families and variants ignored", []string{"claude-sonnet-9", "claude-opus-6-fast", "claude-opus-5.6-1m", "gpt-7", "claude-opus-5.6"}, "claude-opus-5.6"},
		{"empty list keeps the pin", nil, "claude-opus-5.5"},
		{"no match keeps the pin", []string{"gpt-7"}, "claude-opus-5.5"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NewestOfFamily(tc.ids, "claude-opus", "claude-opus-5.5"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}

	f, _ := argvFleet(t, "")
	p := tools.Profile{Name: "lm", Command: "sh", Patterns: "fake", ModelArgs: []string{"--model", "{model}"},
		DefaultModel: "claude-opus-5.5", ModelFamily: "claude-opus", ACP: []string{"--acp"}}
	f.ModelProbe = func(string, tools.Profile) (acp.Models, error) {
		return acp.Models{Available: []acp.ModelInfo{{ModelID: "claude-opus-5.5"}, {ModelID: "claude-opus-5.6"}}}, nil
	}
	if m, err := f.pickModel("lm", p, ""); err != nil || m != "claude-opus-5.6" {
		t.Errorf("model_family: %q %v, want claude-opus-5.6", m, err)
	}
	p.ModelFamily = ""
	if m, _ := f.pickModel("lm", p, ""); m != "claude-opus-5.5" {
		t.Errorf("no model_family: %q, want the pin", m)
	}
}

// ADR-318: a copilot profile set to Fusion in extra_args starts its ACP
// server as auto without --reasoning-effort, even at light effort, and the
// host sets "auto", the id the session offers; Opus keeps its effort.
func TestCopilotFusionACPArgv(t *testing.T) {
	cases := []struct {
		name, config, want string
		effort             bool
	}{
		{"fusion", "[profile.copilot]\nextra_args = [\"--model\", \"fusion\"]\n", "auto", false},
		{"auto", "[profile.copilot]\nextra_args = [\"--model=auto\"]\n", "auto", false},
		{"opus", "", tools.CopilotClaudeModel, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := modelFleet(t, "", c.config)
			p, m, err := f.withModel("copilot", f.Profiles["copilot"], "")
			if err != nil || m != c.want {
				t.Fatalf("withModel = %q, %v; want %q", m, err, c.want)
			}
			argv := p.ACPArgv(tools.Vars{}, tools.Launch{Context: "light", Extra: modelExtra(p, m, f.Prefs.For("copilot").ExtraArgs)})
			if got := tools.ModelArg(argv); got != c.want {
				t.Errorf("argv model %q: %v", got, argv)
			}
			if has := strings.Contains(strings.Join(argv, " "), "--reasoning-effort low"); has != c.effort {
				t.Errorf("effort in argv = %v, want %v: %v", has, c.effort, argv)
			}
		})
	}
}

package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// argvFleet builds a Fleet on a fleet-test-* socket with a profile "pa" whose
// pane writes its prompt argument to <home>/argv.txt and then idles. config is
// the FLEET_CONFIG body ("" = no file).
func argvFleet(t *testing.T, config string) (*Fleet, string) {
	t.Helper()
	home := t.TempDir()
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	out := filepath.Join(home, "argv.txt")
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte(`[pa]
command = "sh"
args = ["-c", "printf '%s' \"$1\" > `+out+`; cat", "sh"]
prompt_args = ["{prompt}"]
patterns = "fake"
`), 0o644)
	cfg := filepath.Join(home, "no-config.toml")
	if config != "" {
		cfg = filepath.Join(home, "config.toml")
		os.WriteFile(cfg, []byte(config), 0o644)
	}
	t.Setenv("FLEET_CONFIG", cfg)
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	return f, out
}

// startedRe matches the start-time line every first prompt carries;
// readArg drops it so prompts compare exactly.
var startedRe = regexp.MustCompile(`\n\nStarted: [^\n]*`)

func readArg(t *testing.T, path string) string {
	t.Helper()
	return startedRe.ReplaceAllString(readRawArg(t, path), "")
}

func readRawArg(t *testing.T, path string) string {
	t.Helper()
	for range 50 {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("pane never wrote %s", path)
	return ""
}

// A dir outside any git repo gets no worktree, so the default effort is
// light (ADR-57).
func TestSpawnPrependsPlaybook(t *testing.T) {
	f, out := argvFleet(t, "")
	dir := t.TempDir() // no .fleet/worker.md here, and f.Home has no worker.md
	if _, err := f.Spawn("pb1", "pa", dir, "fix the bug"); err != nil {
		t.Fatal(err)
	}
	got := readArg(t, out)
	want := playbook.Compose(withTodo(f, "pb1", playbook.Text(playbook.Light)), "fix the bug")
	if got != want {
		t.Fatalf("launch prompt:\n%.200q\nwant\n%.200q", got, want)
	}
	if !strings.HasPrefix(got, "# Fleet worker playbook") || !strings.HasSuffix(got, "## Your task\n\nfix the bug") {
		t.Fatalf("playbook not before the task: %.80q", got)
	}
	if g := f.Store.Load().Agents["pb1"].Goal; g != "fix the bug" {
		t.Errorf("board goal %q, want the user's prompt", g)
	}
}

// Every first prompt ends with the agent's start time, playbook on or off,
// so it can reason about wall-clock time.
func TestFirstPromptCarriesStartTime(t *testing.T) {
	for _, config := range []string{"", "[defaults]\nplaybook = false\n"} {
		f, out := argvFleet(t, config)
		before := time.Now().Truncate(time.Minute)
		if _, err := f.Spawn("st1", "pa", t.TempDir(), "fix the bug"); err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`\n\nStarted: \w{3} (\S+ \S+ \S+) `).FindStringSubmatch(readRawArg(t, out))
		if m == nil {
			t.Fatalf("config %q: no start time in the prompt", config)
		}
		at, err := time.Parse("2006-01-02 15:04 -07:00", m[1])
		if err != nil || at.Before(before) || at.After(time.Now()) {
			t.Errorf("config %q: start time %q (%v), want now", config, m[1], err)
		}
	}
}

// A profile's tool-family layer (ADR-194), then its prompt_note (ADR-156),
// follow the playbook for its agents only; a profile with no family layer of
// its own takes its acp_from profile's.
func TestToolLayersAppended(t *testing.T) {
	f, out := argvFleet(t, "")
	noted := f.Profiles["pa"]
	noted.PromptNote = "Tool note."
	f.Profiles["pn"] = noted
	fam := noted
	fam.FamilyKey = "vibe"
	f.Profiles["pv"] = fam
	from := f.Profiles["pa"]
	from.ACPFrom = "kagent"
	f.Profiles["pk"] = from
	byName := f.Profiles["pa"]
	byName.ACPFrom = "pv" // a profile name, not a family
	if got := ToolLayers(byName, f.Profiles); got != playbook.Family("vibe") {
		t.Errorf("acp_from by profile name: got %.80q, want the vibe layer", got)
	}
	light := strings.TrimRight(playbook.Text(playbook.Light), "\n")
	for i, c := range []struct{ profile, want string }{
		{"pn", light + "\n\nTool note."},
		{"pv", light + "\n\n" + playbook.Family("vibe") + "\n\nTool note."},
		{"pk", light + "\n\n" + playbook.Family("kagent")},
		{"pa", light},
	} {
		os.Remove(out)
		if _, err := f.Spawn(fmt.Sprintf("pn%d", i), c.profile, t.TempDir(), "fix the bug"); err != nil {
			t.Fatal(err)
		}
		if got, want := readArg(t, out), playbook.Compose(withTodo(f, fmt.Sprintf("pn%d", i), c.want), "fix the bug"); got != want {
			t.Errorf("%s prompt:\n%.300q\nwant\n%.300q", c.profile, got, want)
		}
	}
}

// A lean profile's agents get the lean brief in place of the level's
// playbook, then the profile's tool layers (ADR-352).
func TestLeanBriefReplacesThePlaybook(t *testing.T) {
	f, out := argvFleet(t, "")
	p := f.Profiles["pa"]
	p.PromptNote = "Tool note."
	p.Brief = tools.BriefLean
	f.Profiles["pl"] = p
	if _, err := f.Spawn("pl1", "pl", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	lean, _ := playbook.ResolveLean(f.Home, t.TempDir())
	want := playbook.Compose(withTodo(f, "pl1", strings.TrimRight(lean, "\n")+"\n\nTool note."), "fix the bug")
	if got := readArg(t, out); got != want {
		t.Errorf("lean prompt:\n%.300q\nwant\n%.300q", got, want)
	}
}

// The suite is hermetic: a spawn into a temp dir reads no layer from above
// the temp root, even when the home directory the walk stops at is not an
// ancestor of it (a symlinked home, or a test that sets HOME) and TMPDIR sits
// under the user's real home next to ~/.fleet/worker.md (ADR-62).
func TestSpawnIgnoresLayersAboveTheTempRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f, out := argvFleet(t, "")
	if _, err := f.Spawn("pb12", "pa", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if got, want := readArg(t, out), playbook.Compose(withTodo(f, "pb12", playbook.Text(playbook.Light)), "fix the bug"); got != want {
		t.Fatalf("a layer outside the test leaked in:\n%.300q", got)
	}
}

func TestSpawnPlaybookOff(t *testing.T) {
	f, out := argvFleet(t, "[defaults]\nplaybook = false\n")
	if _, err := f.Spawn("pb2", "pa", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if got := readArg(t, out); got != "fix the bug" {
		t.Fatalf("launch prompt %q, want only the prompt", got)
	}
}

// The logged argv hides the whole composed prompt, and the byte count is the
// composed length (not the user's prompt length).
func TestSpawnPlaybookLogRedacted(t *testing.T) {
	logHome := t.TempDir()
	t.Setenv("FLEET_HOME", logHome)
	logx.Init() // first Init in this test binary, so the log lands in logHome
	logFile := filepath.Join(logHome, "logs", "fleet.log")
	if _, err := os.Stat(logFile); err != nil {
		t.Skip("logx already initialised elsewhere in this test binary")
	}
	f, out := argvFleet(t, "")
	if _, err := f.Spawn("pb3", "pa", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	full := readRawArg(t, out)
	b, _ := os.ReadFile(logFile)
	var line string
	for l := range strings.SplitSeq(string(b), "\n") {
		if strings.Contains(l, "msg=started") && strings.Contains(l, "agent=pb3") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no started line in log:\n%s", b)
	}
	if strings.Contains(line, "worker playbook") || strings.Contains(line, "fix the bug") {
		t.Fatalf("prompt leaked into the log: %s", line)
	}
	if want := fmt.Sprintf("<prompt:%d bytes>", len(full)); !strings.Contains(line, want) {
		t.Fatalf("log line lacks %s: %s", want, line)
	}
}

// A prompt too long for tmux new-window goes in a file the launch shell reads
// (ADR-251); one too long for an exec argument falls back to the paste path.
func TestLaunchArgvLongPrompt(t *testing.T) {
	f, _ := argvFleet(t, "")
	p := f.Profiles["pa"]
	v := tools.AgentVars("/nonexistent", "x", "")
	argv, file, embedded := f.launchArgv("x", p, v, tools.Launch{Prompt: "short"})
	if !embedded || file != "" || argv[len(argv)-1] != "short" {
		t.Fatalf("short prompt not embedded: %q file %q", argv, file)
	}
	long := strings.Repeat("y", MaxLaunchCmd+1)
	argv, file, embedded = f.launchArgv("x", p, v, tools.Launch{Prompt: long})
	if !embedded || file == "" {
		t.Fatalf("long prompt not embedded via a file: embedded %v file %q", embedded, file)
	}
	if b, _ := os.ReadFile(file); string(b) != long {
		t.Fatalf("prompt file holds %d bytes, want %d", len(b), len(long))
	}
	if n := len(tools.ShellCommandFile(argv, long, file)); n > MaxLaunchCmd {
		t.Fatalf("launch command %d bytes", n)
	}
	huge := strings.Repeat("y", maxPromptArg+1)
	argv, file, embedded = f.launchArgv("x", p, v, tools.Launch{Prompt: huge})
	if embedded || file != "" {
		t.Fatal("a prompt over the argument cap still embedded")
	}
	if n := len(tools.ShellCommand(argv)); n > MaxLaunchCmd {
		t.Fatalf("launch command %d bytes", n)
	}
}

// End to end: a 20KB prompt reaches the tool whole, as its argument.
func TestSpawnLongPromptViaFile(t *testing.T) {
	f, out := argvFleet(t, "[defaults]\nplaybook = false\nready_timeout = \"3s\"\n")
	long := strings.Repeat("z'\"$ ", 4000)
	if _, err := f.Spawn("pb4", "pa", t.TempDir(), long); err != nil {
		t.Fatalf("spawn with a 20KB prompt: %v", err)
	}
	if got := readArg(t, out); got != strings.TrimRight(long, "\n") {
		t.Fatalf("tool got %d bytes, want the %d-byte prompt", len(got), len(long))
	}
}

// The built-in pro prompt must leave room under MaxLaunchCmd for the user's
// and the repo's layers and the task card, so the next playbook line cannot
// quietly push spawns off the embedded path.
func TestProPromptBudget(t *testing.T) {
	t.Parallel()
	const budget = 10 << 10
	argv := []string{"copilot", "-i", playbook.Compose(playbook.Text(playbook.Pro), "fix the bug")}
	if n := len(tools.ShellCommand(argv)); n > budget {
		t.Fatalf("pro launch command is %d bytes, over the %d-byte budget (MaxLaunchCmd %d): tighten internal/playbook/worker.md", n, budget, MaxLaunchCmd)
	}
}

// ADR-57: the spawn's effort picks the playbook level, and an unknown one is
// refused before anything is started.
func TestSpawnEffortLevel(t *testing.T) {
	f, out := argvFleet(t, "")
	if _, err := f.SpawnWith(SpawnOpts{Effort: "pro"}, "pb5", "pa", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if got, want := readArg(t, out), playbook.Compose(withTodo(f, "pb5", playbook.Text(playbook.Pro)), "fix the bug"); got != want {
		t.Fatalf("effort=pro prompt:\n%.120q\nwant\n%.120q", got, want)
	}
	if _, err := f.SpawnWith(SpawnOpts{Effort: " PRO "}, "pb9", "pa", t.TempDir(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if got := f.Store.Load().Agents["pb9"].Effort; got != "pro" {
		t.Errorf("board kept effort %q, want the canonical name", got)
	}
	if _, err := f.SpawnWith(SpawnOpts{Effort: "full"}, "pb6", "pa", t.TempDir(), "x"); err == nil {
		t.Fatal("effort=full was accepted")
	}
	if _, ok := f.Store.Load().Agents["pb6"]; ok {
		t.Error("a refused effort still put the agent on the board")
	}
}

// Without a worktree the default is light; with one it is pro.
func TestEffortLevel(t *testing.T) {
	t.Parallel()
	cases := []struct {
		effort   string
		worktree bool
		want     playbook.Level
	}{
		{"", false, playbook.Light},
		{"", true, playbook.Pro},
		{"standard", true, playbook.Standard},
		{"light", true, playbook.Light},
		{"nonsense", true, playbook.Pro},
		{"nonsense", false, playbook.Light},
	}
	for _, c := range cases {
		if got := effortLevel(c.effort, c.worktree); got != c.want {
			t.Errorf("effortLevel(%q, %v) = %q, want %q", c.effort, c.worktree, got, c.want)
		}
	}
}

// A queued agent carries its effort to the drain, the way it carries the
// worktree choice and the card (ADR-57).
func TestQueuedAgentKeepsEffort(t *testing.T) {
	f, out := argvFleet(t, "[defaults]\nmax_working = 1\n")
	if _, err := f.Spawn("pb7", "pa", t.TempDir(), "first"); err != nil {
		t.Fatal(err)
	}
	readArg(t, out)
	q, err := f.SpawnWith(SpawnOpts{Effort: "standard"}, "pb8", "pa", t.TempDir(), "second")
	if err != nil {
		t.Fatal(err)
	}
	if q.Status != "queued" {
		t.Fatalf("queued entry: status %q", q.Status)
	}
	if got := f.Store.Load().Agents["pb8"].Effort; got != "standard" {
		t.Fatalf("board kept effort %q", got)
	}
	os.Remove(out)
	var claimed *board.Agent
	f.Store.Update(func(b *board.Board) error { // what claimQueued does under the board lock
		b.Agents["pb8"].Status = "starting"
		c := *b.Agents["pb8"] // the drain launches from the reloaded entry
		claimed = &c
		return nil
	})
	f.startQueued(claimed)
	if got, want := readArg(t, out), playbook.Compose(withTodo(f, "pb8", playbook.Text(playbook.Standard)), "second"); got != want {
		t.Fatalf("drained prompt:\n%.120q\nwant\n%.120q", got, want)
	}
}

// The default with a worktree is the full pro text, and a worktree git
// refused keeps it: that shared checkout is where the process matters most
// (ADR-57).
func TestSpawnDefaultsToProInARepo(t *testing.T) {
	f, out := argvFleet(t, "")
	dir := repo(t)
	// a code spawn ends on the code map note (ADR-207); here there is no graph
	want := strings.TrimRight(playbook.Compose(withTodo(f, "pb10", playbook.Text(playbook.Pro)), "fix the bug"), "\n") + "\n\n" + graph.MapNote(t.Context(), f.Home, dir, nil)
	if _, err := f.Spawn("pb10", "pa", dir, "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if got := readArg(t, out); got != want {
		t.Fatalf("repo spawn prompt:\n%.120q\nwant\n%.120q", got, want)
	}
	if w := f.Store.Load().Agents["pb10"].Worktree; w == nil {
		t.Fatal("no worktree, so this did not test the worktree default")
	}
	// A repo git refuses a worktree in (the branch is checked out there) is
	// still a code task, and that shared checkout needs the full process.
	taken := repo(t)
	git(t, taken, "checkout", "-q", "-b", "fleet/pb11")
	os.Remove(out)
	if _, err := f.Spawn("pb11", "pa", taken, "fix the bug"); err != nil {
		t.Fatal(err)
	}
	want = strings.Replace(want, f.TodoPath("pb10"), f.TodoPath("pb11"), 1)
	if got := readArg(t, out); got != want {
		t.Fatalf("worktree fallback prompt:\n%.120q\nwant\n%.120q", got, want)
	}
	if w := f.Store.Load().Agents["pb11"].Worktree; w != nil {
		t.Fatalf("expected the worktree to be refused, got %+v", w)
	}
}

// A leader is told about its squad tools in its first prompt, whatever the
// effort level and even with the playbook off: the MCP instructions alone
// left a leader hunting for tools it could not name (ADR-58).
func TestLeaderPromptCarriesSquadOrientation(t *testing.T) {
	for _, tc := range []struct{ name, config, prompt string }{
		{"playbook on", "", "run the effort"},
		{"playbook off", "[defaults]\nplaybook = false\n", "run the effort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, out := argvFleet(t, tc.config)
			if _, err := f.SpawnWith(SpawnOpts{Role: Role{Leader: true}}, "ld1", "pa", t.TempDir(), tc.prompt); err != nil {
				t.Fatal(err)
			}
			got := readArg(t, out)
			for _, want := range []string{"fleet_squad_spawn", "report to **you**", "state=blocked"} {
				if !strings.Contains(got, want) {
					t.Errorf("leader prompt lacks %q:\n%.400q", want, got)
				}
			}
			if tc.prompt != "" && !strings.HasSuffix(got, "## Your task\n\n"+tc.prompt) {
				t.Errorf("orientation not before the task: %.120q", got)
			}
		})
	}
}

// A plain agent gets none of it.
// The context level follows the effort level; a leader uses the profile's
// leader entry when there is one (ADR-60).
func TestContextKey(t *testing.T) {
	t.Parallel()
	withLeader := tools.Profile{ContextArgs: map[string][]string{"leader": nil, "light": nil}}
	cases := []struct {
		p      tools.Profile
		lvl    playbook.Level
		leader bool
		want   string
	}{
		{withLeader, playbook.Light, false, "light"},
		{withLeader, playbook.Light, true, "leader"},
		{tools.Profile{}, playbook.Standard, true, "standard"},
	}
	for _, c := range cases {
		if got := contextKey(c.p, c.lvl, c.leader); got != c.want {
			t.Errorf("contextKey(%q, leader=%v) = %q, want %q", c.lvl, c.leader, got, c.want)
		}
	}
}

// withTodo is playbook text with the todo block a spawn of name adds (ADR-283).
func withTodo(f *Fleet, name, text string) string {
	return strings.TrimRight(text, "\n") + "\n\n" + todoBlock(f.TodoPath(name))
}

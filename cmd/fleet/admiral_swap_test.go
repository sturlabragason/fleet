package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/testenv"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestSwapHandoff(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 5, 9, 30, 0, 0, time.UTC)
	head := "Admiral profile swap at 2026-11-05 09:30: copilot → claude-personal. Previous session: abc (resume: copilot --resume abc)."
	if got := swapHandoff("copilot", "claude-personal", "abc", "copilot --resume abc", "open question: deploy?", "pane stuff", at); got != head+"\n\nopen question: deploy?" {
		t.Errorf("kept: %q", got)
	}
	got := swapHandoff("copilot", "claude-personal", "abc", "copilot --resume abc", "", "line 1\nline 2", at)
	if !strings.HasPrefix(got, head+"\n\n") || !strings.HasSuffix(got, "line 1\nline 2") {
		t.Errorf("tail: %q", got)
	}
	if got := swapHandoff("a", "b", "", "", "", "", at); !strings.Contains(got, "Previous session: unknown (resume: n/a).") {
		t.Errorf("no id: %q", got)
	}
	big := strings.Repeat("é line\n", 2000)
	for _, g := range []string{swapHandoff("a", "b", "x", "", big, "", at), swapHandoff("a", "b", "x", "", "", big, at)} {
		if len(g)+1 > handoffCap() || !strings.HasPrefix(g, "Admiral profile swap at") || !utf8.ValidString(g) {
			t.Errorf("cap: %d bytes", len(g))
		}
	}
	if got := paneTail("a\nb\nc\n\n  \n", 2); got != "b\nc" {
		t.Errorf("paneTail %q", got)
	}
}

// admiralFleet is testFleet with an admiral pane in fleet:main running the
// fake profile and extra profiles: res (resumable), broken (dies at once)
// envy (sets an env var only the admiral may see) and flaky (resumable, but
// the resume dies at once).
func admiralFleet(t *testing.T) (*fleet.Fleet, string) {
	t.Helper()
	f := testFleet(t)
	t.Setenv("FLEET_ADMIRAL_START_WAIT", "400ms")
	toml := `[fake]
command = "sh"
args = ["-c", "sleep 300"]
launch_id = ["--sid", "{id}"]
patterns = "fake"
[sup2]
command = "sh"
args = ["-c", "sleep 301"]
patterns = "fake"
[res]
command = "sh"
args = ["-c", "sleep 302"]
launch_id = ["--sid", "{id}"]
resume = ["--resume", "{id}"]
patterns = "fake"
[flaky]
command = "sh"
args = ["-c", "case \"$0\" in --resume) exit 1;; esac; sleep 304"]
launch_id = ["--sid", "{id}"]
resume = ["--resume", "{id}"]
patterns = "fake"
[broken]
command = "false"
patterns = "fake"
[envy]
command = "sh"
args = ["-c", "sleep 303"]
launch_id = ["--sid", "{id}"]
env = { ADMIRAL_ONLY = "secret-dir" }
prompt_args = ["{prompt}"]
patterns = "fake"
`
	if err := os.WriteFile(filepath.Join(f.Home, "tools.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	ps, err := tools.Load(f.Home)
	if err != nil {
		t.Fatal(err)
	}
	f.Profiles = ps
	sup, err := f.T.Run("new-session", "-d", "-s", fleet.Session, "-n", "main", "-P", "-F", "#{pane_id}", "sh -c 'echo admiral was here; sleep 300'")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	f.T.SetPaneOption(sup, "@role", "sup")
	f.T.SetPaneOption(sup, "remain-on-exit", "on")
	// The swap's handoff captures this pane, so wait until it has drawn.
	testenv.Eventually(t, 5*time.Second, "the admiral pane to draw", func() bool {
		out, _ := f.T.Capture(sup, 0)
		return strings.Contains(out, "admiral was here")
	})
	return f, sup
}

func paneFmt(t *testing.T, f *fleet.Fleet, pane, format string) string {
	t.Helper()
	out, _ := f.T.Run("display-message", "-p", "-t", pane, format)
	return out
}

func TestSwapAdmiralEndToEnd(t *testing.T) {
	f, sup := admiralFleet(t)
	started := time.Now().Add(-time.Hour)
	supervisor.Save(f.Home, supervisor.Session{SessionID: "old-id", Profile: "fake", PaneID: sup, Started: started, Generation: 1})
	// An agent on the board must not be touched by the swap.
	ag, err := f.Spawn("a1", "fake", f.Home, "")
	if err != nil {
		t.Fatal(err)
	}
	agPid := paneFmt(t, f, ag.PaneID, "#{pane_pid}")

	if _, err := swapAdmiralOf(f, supervisor.Main, "nope"); err == nil || err.Error() != `no profile "nope"; kept fake` {
		t.Fatalf("unknown: %v", err)
	}

	msg, err := swapAdmiralOf(f, supervisor.Main, "envy")
	if err != nil || msg != "admiral → envy · gen 2 (handoff written)" {
		t.Fatalf("swap: %q %v", msg, err)
	}
	s, _ := supervisor.Load(f.Home)
	if s.Profile != "envy" || s.Generation != 2 || s.Previous != "old-id" || s.PaneID != sup {
		t.Errorf("session %+v", s)
	}
	if got := supervisor.LoadChoice(f.Home); got != "envy" {
		t.Errorf("choice %q", got)
	}
	if got := paneFmt(t, f, sup, "#{@fleet_admiral_profile}|#{@role}"); got != "envy|sup" {
		t.Errorf("pane options %q", got)
	}
	if sc := paneFmt(t, f, sup, "#{pane_start_command}"); !strings.Contains(sc, "sleep 303") || !strings.Contains(sc, "fleet_brief") {
		t.Errorf("start command %q", sc)
	}
	h, _, _ := supervisor.ReadHandoffOf(f.Home, supervisor.Main)
	if !strings.HasPrefix(h, "Admiral profile swap at ") || !strings.Contains(h, ": fake → envy. Previous session: old-id (resume: n/a).") || !strings.Contains(h, "admiral was here") {
		t.Errorf("handoff %q", h)
	}
	// Agents keep their own pane and never see the admiral's env.
	if got := paneFmt(t, f, ag.PaneID, "#{pane_pid}"); got != agPid {
		t.Errorf("agent pane respawned: %s -> %s", agPid, got)
	}
	if out, err := f.T.Run("show-environment", "-t", fleet.Session, "ADMIRAL_ONLY"); err == nil {
		t.Errorf("admiral env leaked into the session: %q", out)
	}
	if b := f.Store.Load().Agents["a1"]; b == nil || b.Profile != "fake" || b.PaneID != ag.PaneID {
		t.Errorf("agent board entry changed: %+v", b)
	}

	// A profile that dies at once: envy can't resume, so a fresh envy admiral
	// comes back and session.json records it; the choice is left alone.
	envyID := s.SessionID
	_, err = swapAdmiralOf(f, supervisor.Main, "broken")
	if err == nil || err.Error() != "admiral profile broken failed to start; kept envy" {
		t.Fatalf("broken: %v", err)
	}
	s, _ = supervisor.Load(f.Home)
	if s.Profile != "envy" || s.SessionID == "" || s.SessionID == envyID || s.Previous != envyID || s.Generation != 3 {
		t.Errorf("fresh restore not recorded: %+v (old id %s)", s, envyID)
	}
	if sc := paneFmt(t, f, sup, "#{pane_start_command}"); !strings.Contains(sc, "--sid "+s.SessionID) {
		t.Errorf("restored command %q", sc)
	}
	if got := supervisor.LoadChoice(f.Home); got != "envy" {
		t.Errorf("choice after failure %q", got)
	}
	if paneFmt(t, f, sup, "#{pane_dead}") != "0" || !strings.Contains(paneFmt(t, f, sup, "#{pane_start_command}"), "sleep 303") {
		t.Errorf("old admiral not restored: %q", paneFmt(t, f, sup, "#{pane_start_command}"))
	}
	if got := paneFmt(t, f, sup, "#{@fleet_admiral_profile}"); got != "envy" {
		t.Errorf("border profile after restore %q", got)
	}
	if h, _, _ := supervisor.ReadHandoffOf(f.Home, supervisor.Main); !strings.Contains(h, "envy → broken") {
		t.Errorf("failed swap must leave its handoff: %q", h)
	}
	// The retry must not keep the failed swap's automatic handoff.
	if _, err := swapAdmiralOf(f, supervisor.Main, "sup2"); err != nil {
		t.Fatal(err)
	}
	if h, _, _ := supervisor.ReadHandoffOf(f.Home, supervisor.Main); strings.Contains(h, "envy → broken") || !strings.Contains(h, ": envy → sup2.") {
		t.Errorf("retry reused the auto handoff: %q", h)
	}
}

// A failed swap from a profile without resume records the fresh old admiral.
// A resumable old admiral comes back on its own session: nothing is saved.
func TestFailedSwapResumeRestore(t *testing.T) {
	f, sup := admiralFleet(t)
	supervisor.Save(f.Home, supervisor.Session{SessionID: "sess-1", Profile: "res", PaneID: sup, Started: time.Now().Add(-time.Hour), Generation: 4})
	before, _ := os.ReadFile(filepath.Join(supervisor.DirOf(f.Home, supervisor.Main), "session.json"))
	if _, err := swapAdmiralOf(f, supervisor.Main, "broken"); err == nil {
		t.Fatal("broken started")
	}
	after, _ := os.ReadFile(filepath.Join(supervisor.DirOf(f.Home, supervisor.Main), "session.json"))
	if string(before) != string(after) {
		t.Errorf("session.json changed:\n%s\n%s", before, after)
	}
	if sc := paneFmt(t, f, sup, "#{pane_start_command}"); paneFmt(t, f, sup, "#{pane_dead}") != "0" || !strings.Contains(sc, "--resume sess-1") {
		t.Errorf("not resumed: %q", sc)
	}
}

// When the resume itself dies (a failed restart, or a restore after a failed
// swap) a fresh old-profile admiral starts with a handoff and is recorded.
func TestResumeDiesFreshFallback(t *testing.T) {
	f, sup := admiralFleet(t)
	supervisor.Save(f.Home, supervisor.Session{SessionID: "sess-1", Profile: "flaky", PaneID: sup, Started: time.Now().Add(-time.Hour), Generation: 3})
	err := cmdAdmiralRestart(f, nil)
	if err == nil || !strings.Contains(err.Error(), "could not resume") || strings.Contains(err.Error(), "restore failed") {
		t.Fatalf("restart: %v", err)
	}
	s, _ := supervisor.Load(f.Home)
	if s.Profile != "flaky" || s.SessionID == "" || s.SessionID == "sess-1" || s.Previous != "sess-1" || s.Generation != 4 {
		t.Errorf("session %+v", s)
	}
	sc := paneFmt(t, f, sup, "#{pane_start_command}")
	if paneFmt(t, f, sup, "#{pane_dead}") != "0" || !strings.Contains(sc, "--sid "+s.SessionID) {
		t.Errorf("fresh admiral not running: %q", sc)
	}
	if h, _, _ := supervisor.ReadHandoffOf(f.Home, supervisor.Main); !strings.HasPrefix(h, swapPrefix) || !strings.Contains(h, "flaky → flaky. Previous session: sess-1") {
		t.Errorf("fallback handoff %q", h)
	}

	// Swap to broken: the resume restore of flaky dies too, so fresh again.
	freshID := s.SessionID
	if _, err := swapAdmiralOf(f, supervisor.Main, "broken"); err == nil || strings.Contains(err.Error(), "restore failed") {
		t.Fatalf("broken: %v", err)
	}
	s, _ = supervisor.Load(f.Home)
	if s.Profile != "flaky" || s.SessionID == freshID || s.Previous != freshID || s.Generation != 5 || paneFmt(t, f, sup, "#{pane_dead}") != "0" {
		t.Errorf("after failed swap: %+v", s)
	}
}

func TestKeptHandoff(t *testing.T) {
	home := t.TempDir()
	f := &fleet.Fleet{Home: home}
	old := supervisor.Session{Started: time.Now().Add(-time.Minute)}
	supervisor.WriteHandoffOf(home, supervisor.Main, "open: deploy")
	if got := keptHandoffOf(f, supervisor.Main, old); got != "open: deploy" {
		t.Errorf("own handoff: %q", got)
	}
	supervisor.WriteHandoffOf(home, supervisor.Main, swapPrefix+" 2026-11-05 09:30: a → b. Previous session: x (resume: n/a).")
	if got := keptHandoffOf(f, supervisor.Main, old); got != "" {
		t.Errorf("auto handoff kept: %q", got)
	}
	if got := keptHandoffOf(f, supervisor.Main, supervisor.Session{Started: time.Now().Add(time.Minute)}); got != "" {
		t.Errorf("older handoff kept: %q", got)
	}
}

func TestRestartResumesSameSession(t *testing.T) {
	f, sup := admiralFleet(t)
	started := time.Now().Add(-time.Hour).Round(time.Second)
	supervisor.Save(f.Home, supervisor.Session{SessionID: "sess-1", Profile: "res", PaneID: sup, Started: started, Generation: 3, Previous: "p0"})
	pid0 := paneFmt(t, f, sup, "#{pane_pid}")
	if err := cmdAdmiralRestart(f, nil); err != nil {
		t.Fatal(err)
	}
	if pid := paneFmt(t, f, sup, "#{pane_pid}"); pid == pid0 {
		t.Error("pane not respawned")
	}
	if sc := paneFmt(t, f, sup, "#{pane_start_command}"); !strings.Contains(sc, "--resume sess-1") || strings.Contains(sc, "fleet_brief") {
		t.Errorf("restart command %q", sc)
	}
	s, _ := supervisor.Load(f.Home)
	if s.SessionID != "sess-1" || s.Generation != 3 || s.Previous != "p0" || !s.Started.Equal(started) || s.Profile != "res" {
		t.Errorf("session %+v", s)
	}
	if got := supervisor.LoadChoice(f.Home); got != "res" {
		t.Errorf("choice %q", got)
	}
	if msg, err := swapAdmiralOf(f, supervisor.Main, "res"); err != nil || msg != "admiral restarted on res (resumed sess-1)" {
		t.Errorf("profile <current>: %q %v", msg, err)
	}
}

// Running `fleet admiral profile` or `fleet admiral reset` from inside the
// admiral's own pane must detach via tmux run-shell instead of killing itself
// with respawn-pane -k before saving session.json, choice, and pane options
// (live, 2026-12-29: agy ran `fleet admiral profile gemini-copilot` from %0,
// leaving session.json stamped as agy and stalling every [fleet] report wake).
func TestSwapAndResetFromInsideAdmiralPane(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fleet")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build fleet: %v\n%s", err, out)
	}
	f, sup := admiralFleet(t)
	supervisor.Save(f.Home, supervisor.Session{SessionID: "old-id", Profile: "fake", PaneID: sup, Started: time.Now().Add(-time.Hour), Generation: 1})
	f.T.SetPaneOption(sup, "@fleet_admiral_profile", "fake")

	env := fmt.Sprintf("FLEET_HOME=%s FLEET_SOCKET=%s FLEET_CONFIG=%s FLEET_ADMIRAL_START_WAIT=300ms FLEET_ADMIRAL_DIR=%s",
		tools.Quote(f.Home), tools.Quote(f.T.Socket), tools.Quote(filepath.Join(f.Home, "no-config.toml")), tools.Quote(f.Home))

	// Case 1: invoked inside the admiral pane with TMUX_PANE stripped
	// (tests both in-pane detection and process-ancestry fallback).
	cmd := fmt.Sprintf("env -u TMUX -u TMUX_PANE %s %s admiral profile envy; sleep 300", env, tools.Quote(bin))
	if _, err := f.T.Run("respawn-pane", "-k", "-t", sup, "sh", "-c", cmd); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, 5*time.Second, "in-pane swap to persist session.json and @fleet_admiral_profile", func() bool {
		s, ok := supervisor.Load(f.Home)
		return ok && s.Profile == "envy" && s.Generation == 2 && paneFmt(t, f, sup, "#{@fleet_admiral_profile}") == "envy"
	})
	if got := supervisor.LoadChoice(f.Home); got != "envy" {
		t.Errorf("choice after in-pane swap: %q, want envy", got)
	}

	// Case 2: `fleet admiral reset` invoked inside the admiral pane.
	cmd = fmt.Sprintf("%s %s admiral reset; sleep 300", env, tools.Quote(bin))
	if _, err := f.T.Run("respawn-pane", "-k", "-t", sup, "sh", "-c", cmd); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, 5*time.Second, "in-pane reset to persist generation 3", func() bool {
		s, ok := supervisor.Load(f.Home)
		return ok && s.Profile == "envy" && s.Generation == 3
	})
}

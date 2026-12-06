package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

func TestAutoResumeOrder(t *testing.T) {
	now := time.Now()
	lost := func(name, from string, mod func(*board.Agent)) *board.Agent {
		a := &board.Agent{Name: name, Status: "lost", LostFrom: from, LostTold: true}
		if mod != nil {
			mod(a)
		}
		return a
	}
	as := []*board.Agent{
		lost("w-member", "working", nil),
		lost("w-lead", "working", func(a *board.Agent) { a.Leader = true }),
		lost("i-idle", "idle", func(a *board.Agent) { a.Interactive = true }),
		lost("idle", "idle", nil),
		lost("done", "working", func(a *board.Agent) {
			a.Report = &board.Report{State: "done", At: now}
			a.PromptAt = now.Add(-time.Minute)
		}),
		lost("done-then-prompted", "stuck", func(a *board.Agent) {
			a.Report = &board.Report{State: "done", At: now.Add(-time.Hour)}
			a.PromptAt = now
		}),
		lost("tried", "", nil),
		lost("untold", "working", func(a *board.Agent) { a.LostTold = false }),
		{Name: "parked", Status: "parked", LostFrom: "working", LostTold: true},
	}
	var got []string
	for _, a := range resumeOrder(as) {
		got = append(got, a.Name)
	}
	want := "i-idle w-lead done-then-prompted w-member"
	if strings.Join(got, " ") != want {
		t.Errorf("resume order %v, want %s", got, want)
	}
}

// A reboot simulated as ADR-297's test plan says (tmux server killed, boot
// id changed): fleet resumes the interactive agent first and without a
// prompt, then the one that was working with a continue, holding off while
// memory is low or max_working is full; idle and done agents stay lost.
func TestRebootAutoResumesInterruptedWorkFirst(t *testing.T) {
	f, cfg := parkFleet(t, "[defaults]\nready_timeout = \"5s\"\n")
	idle := true
	fakeAdm(f, nil, &idle)
	f.boot = "boot-1"
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, "wip.txt"), []byte("half done"), 0o644); err != nil {
		t.Fatal(err)
	}
	no := false
	for _, s := range []struct {
		name, dir   string
		interactive bool
	}{{"i1", f.Home, true}, {"w1", repo, false}, {"d1", f.Home, false}, {"x1", f.Home, false}} {
		if _, err := f.SpawnWith(SpawnOpts{Worktree: &no, Role: Role{Interactive: s.interactive}}, s.name, "res", s.dir, ""); err != nil {
			t.Fatal(err)
		}
		waitPane(t, f, s.name)
	}
	f.Refresh()
	// The statuses the machine stopped in.
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["i1"].Status, b.Agents["w1"].Status = "idle", "working"
		b.Agents["d1"].Status, b.Agents["x1"].Status = "idle", "working"
		b.Agents["x1"].Report = &board.Report{State: "done", At: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.T.KillServer()
	f.boot = "boot-2"
	f.Refresh()
	if _, err := f.T.Run("new-session", "-d", "-s", "after-boot"); err != nil {
		t.Fatal(err)
	}
	st := func(n string) string { return f.Store.Load().Agents[n].Status }

	// max_working full: a start that holds a slot.
	os.WriteFile(cfg, []byte("[defaults]\nmax_working = 1\nready_timeout = \"5s\"\n[memory]\nmin_free = \"4GB\"\n"), 0o644)
	f.FreeMem = func() (uint64, error) { return 8 << 30, nil }
	putAgent(t, f, "busy", "starting", 0, "")
	f.Housekeeping = true
	f.Refresh()
	if st("i1") != "lost" || st("w1") != "lost" {
		t.Fatalf("woke over max_working: i1 %s, w1 %s", st("i1"), st("w1"))
	}
	if err := f.Store.Update(func(b *board.Board) error { delete(b.Agents, "busy"); return nil }); err != nil {
		t.Fatal(err)
	}
	f.FreeMem = func() (uint64, error) { return 1 << 30, nil }
	f.Refresh()
	if st("i1") != "lost" {
		t.Fatalf("woke under the memory floor: i1 %s", st("i1"))
	}

	f.FreeMem = func() (uint64, error) { return 8 << 30, nil }
	f.Refresh()
	if st("i1") == "lost" || st("w1") != "lost" {
		t.Fatalf("first wake: i1 %s, w1 %s; want i1 woken, w1 still lost", st("i1"), st("w1"))
	}
	// The woken i1 holds the one slot; with room, w1 follows.
	os.WriteFile(cfg, []byte("[defaults]\nmax_working = 5\nready_timeout = \"5s\"\n[memory]\nmin_free = \"4GB\"\n"), 0o644)
	for end := time.Now().Add(15 * time.Second); st("w1") == "lost" && time.Now().Before(end); {
		time.Sleep(200 * time.Millisecond)
		f.Refresh()
	}
	if st("w1") == "lost" {
		t.Fatal("w1 was never resumed")
	}
	f.Refresh()
	if st("d1") != "lost" || st("x1") != "lost" {
		t.Errorf("idle or done agent resumed: d1 %s, x1 %s", st("d1"), st("x1"))
	}
	screen := func(n string) string {
		out, _ := f.T.Capture(f.paneOf(n), 20)
		return out
	}
	for end := time.Now().Add(5 * time.Second); !strings.Contains(screen("w1"), "machine restarted") && time.Now().Before(end); {
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(screen("w1"), "machine restarted") {
		t.Errorf("w1 got no continue: %q", screen("w1"))
	}
	if s := screen("i1"); strings.Contains(s, "machine restarted") || !strings.Contains(s, "mode=resumed-") {
		t.Errorf("interactive i1 must resume with nothing typed: %q", s)
	}

	ms, err := f.Mail().Inbox("admiral", true, 10)
	if err != nil {
		t.Fatal(err)
	}
	var report string
	for _, m := range ms {
		if strings.Contains(m.Text, "machine restarted") {
			report += m.Text
		}
	}
	for _, want := range []string{"i1 (interactive, no prompt)", "w1", "d1 (idle)", "x1 (done)", "Uncommitted changes in " + repo + " (w1)"} {
		if !strings.Contains(report, want) {
			t.Errorf("lost report lacks %q: %s", want, report)
		}
	}
}

// An agent lost with its ACP host's unsent prompts gets them held, not
// replayed; only fleet's own prompt goes to the new host.
func TestWakeHoldsALostAgentsUnsentPrompts(t *testing.T) {
	f, _ := parkFleet(t, "")
	pf := ACPPromptPath(f.Home, "a1")
	os.MkdirAll(filepath.Dir(pf), 0o700)
	os.WriteFile(pf, []byte("old queued prompt"), 0o600)
	if err := f.wakePromptFile(&board.Agent{Name: "a1", Status: "lost"}, RebootResumeText); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(pf, []byte("second loss"), 0o600)
	if err := f.wakePromptFile(&board.Agent{Name: "a1", Status: "lost"}, RebootResumeText); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(pf + ".held"); string(b) != "old queued prompt\nsecond loss\n" {
		t.Errorf("held file: %q", b)
	}
	if b, _ := os.ReadFile(pf); string(b) != RebootResumeText {
		t.Errorf("prompt file: %q", b)
	}
	os.Remove(pf + ".held")
	os.WriteFile(pf, []byte("parked queue"), 0o600)
	if err := f.wakePromptFile(&board.Agent{Name: "a1", Status: "parked"}, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(pf); string(b) != "parked queue" {
		t.Errorf("a parked agent's queue must still go to its next host: %q", b)
	}
}

// Main may wake another admiral's lost agent while that admiral is not
// running; the agent stays that admiral's.
func TestMayWakeLostAgentOfAbsentAdmiral(t *testing.T) {
	f, _ := parkFleet(t, "")
	if _, err := supervisor.Add(f.Home, "second", "res", 5); err != nil {
		t.Fatal(err)
	}
	running := false
	f.AdmiralPane = func(string) AdmiralView {
		if running {
			return AdmiralView{Pane: "%9"}
		}
		return AdmiralView{}
	}
	for _, c := range []struct {
		st      string
		running bool
		ok      bool
	}{{"lost", false, true}, {"lost", true, false}, {"parked", false, false}} {
		running = c.running
		if err := f.Store.Update(func(b *board.Board) error {
			a := &board.Agent{Name: "a1", Status: c.st, Profile: "res", Dir: f.Home}
			a.SetOwner("second")
			b.Agents["a1"] = a
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.MayWake("", "a1"); (err == nil) != c.ok {
			t.Errorf("%s, owner running %v: MayWake = %v, want ok %v", c.st, c.running, err, c.ok)
		}
	}
}

// A lost ACP agent with no session id cannot be resumed, so a wake queues
// it again from its goal and card; a parked ACP one with none is still
// refused.
func TestWakeRequeuesALostACPAgentWithNoSession(t *testing.T) {
	f, _ := parkFleet(t, "")
	pf := ACPPromptPath(f.Home, "a1")
	os.MkdirAll(filepath.Dir(pf), 0o700)
	os.WriteFile(pf, []byte("unsent"), 0o600)
	for _, c := range []struct {
		st, driver string
		queued     bool
	}{{"parked", board.DriverACP, false}, {"lost", board.DriverACP, true}} {
		card := &board.Card{Goal: "fix it"}
		if err := f.Store.Update(func(b *board.Board) error {
			b.Agents["a1"] = &board.Agent{Name: "a1", Status: c.st, Driver: c.driver, Profile: "res", Dir: f.Home, Goal: "fix it", Card: card, LostFrom: "working"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		a, err := f.Wake("a1", true)
		if !c.queued {
			if err == nil {
				t.Errorf("%s %q: wake with no session id should fail", c.st, c.driver)
			}
			continue
		}
		if err != nil {
			t.Fatalf("lost ACP: %v", err)
		}
		cur := f.Store.Load().Agents["a1"]
		if a.Status != "queued" || cur.Status != "queued" || !cur.NoWorktree || cur.LostFrom != "" || cur.Card == nil || cur.Goal != "fix it" {
			t.Errorf("requeued entry: %+v", cur)
		}
		if b, _ := os.ReadFile(pf + ".held"); string(b) != "unsent\n" {
			t.Errorf("unsent prompts not held: %q", b)
		}
	}
}

package fleet

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestAdmiralACPArgv(t *testing.T) {
	t.Parallel()
	copilot := tools.Profile{Command: "copilot", ACP: []string{"--acp"}, Args: []string{"--model", "m1"}}
	agentMode := copilot
	agentMode.ACPModes = map[string]string{"interactive": "#agent"}
	for _, c := range []struct {
		name, adm, resume, boot string
		p                       tools.Profile
		want                    []string // in order, not necessarily adjacent
		not                     []string
		keepTranscript          bool
	}{
		{name: "fresh main with boot", adm: "main", boot: "hello", p: copilot,
			want: []string{"acp-host", "admiral", "--prompt-file", "--mode", AdmiralACPMode, "--admiral", "--", "copilot", "--model", "m1", "--acp", "--available-tools"},
			not:  []string{"--session"}},
		{name: "resume other admiral", adm: "print", resume: "S1", p: copilot,
			want:           []string{"acp-host", "admiral.print", "--session", "S1", "--admiral", "--", "copilot"},
			not:            []string{"--prompt-file"},
			keepTranscript: true},
		{name: "profile names its agent mode", adm: "main", p: agentMode,
			want: []string{"--mode", "#agent", "--admiral"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &Fleet{Home: t.TempDir(), Exe: "/bin/fleet"}
			box := "admiral"
			if c.adm != "main" {
				box = "admiral." + c.adm
			}
			tr := acphost.TranscriptPath(f.Home, box)
			os.MkdirAll(acphost.Dir(f.Home), 0o700)
			os.WriteFile(tr, []byte(`{"kind":"session","session_id":"OLD"}`+"\n"), 0o600)
			argv, err := f.AdmiralACPArgv(c.adm, "copilot", c.p, tools.Vars{Fleet: f.Exe, Name: "admiral"}, "/d", c.resume, c.boot, []string{"--available-tools", "fleet"})
			if err != nil {
				t.Fatal(err)
			}
			i := 0
			for _, a := range argv {
				if i < len(c.want) && a == c.want[i] {
					i++
				}
			}
			if i < len(c.want) {
				t.Errorf("argv %q lacks %q in order", argv, c.want[i:])
			}
			for _, n := range c.not {
				if slices.Contains(argv, n) {
					t.Errorf("argv %q has %q", argv, n)
				}
			}
			if _, err := os.Stat(tr); (err == nil) != c.keepTranscript {
				t.Errorf("transcript kept = %v, want %v", err == nil, c.keepTranscript)
			}
			if b, _ := os.ReadFile(ACPPromptPath(f.Home, box)); string(b) != c.boot {
				t.Errorf("prompt file = %q, want %q", b, c.boot)
			}
		})
	}
}

// A wake for an admiral on ACP goes to its host as a prompt and is never
// typed into the pane; a tmux admiral is still typed into (ADR-227).
func TestWakeACPAdmiral(t *testing.T) {
	for _, driver := range []string{board.DriverACP, ""} {
		t.Run("driver="+driver, func(t *testing.T) {
			f := squadFleet(t)
			if err := supervisor.Save(f.Home, supervisor.Session{SessionID: "S1", Driver: driver}); err != nil {
				t.Fatal(err)
			}
			h := &stubHost{}
			h.serve(t, f.Home, "admiral")
			f.SupPane = func() AdmiralView { return AdmiralView{Pane: "%main", Idle: true, Box: true} }
			var typed []string
			f.TypeText = func(pane, text string) error { typed = append(typed, text); return nil }
			f.PressKeys = func(string, ...string) error { return nil }
			spawnFor(t, f, "main", "w1")
			if _, err := f.Report("w1", "done", "shipped"); err != nil {
				t.Fatal(err)
			}
			f.DeliverWake()
			prompted := slices.ContainsFunc(h.ops(), func(o string) bool {
				return strings.HasPrefix(o, acphost.OpPrompt+":") && strings.Contains(o, "w1")
			})
			if acp := driver == board.DriverACP; prompted != acp || (len(typed) > 0) == acp {
				t.Fatalf("ops %q typed %q, want acp prompt %v", h.ops(), typed, acp)
			}
		})
	}
}

func TestSyncACPAdmiralSession(t *testing.T) {
	f := &Fleet{Home: t.TempDir()}
	os.MkdirAll(acphost.Dir(f.Home), 0o700)
	os.WriteFile(acphost.TranscriptPath(f.Home, "admiral"), []byte(`{"kind":"session","session_id":"NEW"}`+"\n"), 0o600)
	for _, c := range []struct{ driver, want string }{{"", "OLD"}, {board.DriverACP, "NEW"}} {
		supervisor.Save(f.Home, supervisor.Session{SessionID: "OLD", Driver: c.driver})
		if got := f.SyncACPAdmiralSession("main"); got != (c.driver != "") {
			t.Errorf("driver %q: on acp = %v", c.driver, got)
		}
		if s, _ := supervisor.LoadOf(f.Home, "main"); s.SessionID != c.want {
			t.Errorf("driver %q: session %q, want %q", c.driver, s.SessionID, c.want)
		}
	}
}

// A respawn stops the old admiral host and waits until its socket is gone,
// so the new host can take the name (ADR-227).
func TestStopAdmiralHost(t *testing.T) {
	for adm, box := range map[string]string{"main": "admiral", "print": "admiral.print"} {
		home := t.TempDir()
		h := &stubHost{exitAfter: 50 * time.Millisecond}
		h.serve(t, home, box)
		(&Fleet{Home: home}).StopAdmiralHost(adm)
		if ops := h.ops(); !slices.Contains(ops, acphost.OpStop) {
			t.Errorf("%s: ops %q, want stop", adm, ops)
		}
		if _, err := acphost.Call(home, box, acphost.Request{Op: acphost.OpState}, time.Second); !errors.Is(err, acphost.ErrNoHost) {
			t.Errorf("%s: host still up: %v", adm, err)
		}
	}
	(&Fleet{Home: t.TempDir()}).StopAdmiralHost("main") // no host: returns at once
}

// An ACP admiral's fleet_wait polls its host for held prompts, as an ACP
// agent's does; a tmux admiral has nothing to poll (ADR-233).
func TestQueuedTakerACPAdmiral(t *testing.T) {
	for _, driver := range []string{board.DriverACP, ""} {
		t.Run("driver="+driver, func(t *testing.T) {
			f := squadFleet(t)
			if err := supervisor.Save(f.Home, supervisor.Session{SessionID: "S1", Driver: driver}); err != nil {
				t.Fatal(err)
			}
			h := &stubHost{}
			h.serve(t, f.Home, "admiral")
			take := f.QueuedTaker("admiral")
			if (take != nil) != (driver == board.DriverACP) {
				t.Fatalf("taker set = %v for driver %q", take != nil, driver)
			}
			if take == nil {
				return
			}
			take()
			if !slices.Contains(h.ops(), acphost.OpTake) {
				t.Fatalf("ops %q, want a take", h.ops())
			}
		})
	}
}

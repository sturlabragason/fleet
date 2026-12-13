package tips

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func none() map[string]bool { return map[string]bool{} }

func TestChoose(t *testing.T) {
	cfg := DefaultConfig()
	tests := []struct {
		name   string
		st     State
		sig    Signals
		used   map[string]bool
		now    time.Time
		want   string // tip id, "" for none
		wantIn string // substring of the filled line
	}{
		{name: "nothing fired: rotation starts at the top", want: "deck"},
		{name: "open asks fire deck", sig: Signals{OpenAsks: 3}, want: "deck"},
		{name: "deck used: rotation instead", sig: Signals{OpenAsks: 3}, used: map[string]bool{"deck": true}, want: "checkpoints"},
		{name: "panels closed fires panels", sig: Signals{PanelsClosed: true}, want: "panels", wantIn: `say "open the panels beside you"`},
		{name: "panels in use: not suggested", sig: Signals{PanelsClosed: true}, used: map[string]bool{"panels": true}, want: "deck"},
		{name: "broken agent names itself", sig: Signals{Broken: "api", Agent: "web"}, want: "rollback", wantIn: `say "roll api back`},
		{name: "rotation names an agent off the board", sig: Signals{Agent: "docs-site2"}, st: State{Shown: map[string]time.Time{"deck": t0}}, want: "checkpoints", wantIn: `say "show docs-site2's checkpoints"`},
		{name: "hidden is skipped", sig: Signals{Broken: "api"}, st: State{Hidden: map[string]bool{"rollback": true}}, want: "deck"},
		{name: "too soon after the last tip", sig: Signals{OpenAsks: 5}, st: State{Last: t0.Add(-time.Minute)}, want: ""},
		{name: "current stays up", sig: Signals{OpenAsks: 5}, st: State{Current: &Current{ID: "away", At: t0.Add(-time.Minute)}}, want: "away"},
		{name: "current expires into a gap", st: State{Current: &Current{ID: "away", At: t0.Add(-time.Hour)}}, want: ""},
		{name: "a timely tip shown today waits", sig: Signals{OpenAsks: 3}, st: State{Shown: map[string]time.Time{"deck": t0.Add(-time.Hour)}}, want: "checkpoints"},
		{name: "rotation picks the one shown longest ago", st: State{Shown: map[string]time.Time{"deck": t0.Add(-8 * 24 * time.Hour)}}, want: "checkpoints"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := tc.st
			for _, m := range []*map[string]time.Time{&st.Shown, &st.Used} {
				if *m == nil {
					*m = map[string]time.Time{}
				}
			}
			if st.Hidden == nil {
				st.Hidden = map[string]bool{}
			}
			used := tc.used
			if used == nil {
				used = none()
			}
			got, ok, _ := Choose(&st, tc.sig, func() map[string]bool { return used }, cfg, t0)
			if id := map[bool]string{true: got.ID}[ok]; id != tc.want {
				t.Fatalf("got %q (%v), want %q", got.ID, ok, tc.want)
			}
			if !strings.Contains(got.Text(), tc.wantIn) {
				t.Errorf("text %q lacks %q", got.Text(), tc.wantIn)
			}
		})
	}
}

func TestChooseOffClearsCurrent(t *testing.T) {
	st := Load(t.TempDir())
	st.Current = &Current{ID: "away", At: t0}
	if _, ok, changed := Choose(st, Signals{}, none, Config{Off: true}, t0); ok || !changed || st.Current != nil {
		t.Fatalf("off: ok %v changed %v current %v", ok, changed, st.Current)
	}
}

// One tip at a time reaches the admiral once; hiding it takes it down.
func TestStateRoundTrip(t *testing.T) {
	home := t.TempDir()
	cfg := DefaultConfig()
	if tip, ok := Next(home, Signals{Broken: "api"}, cfg, t0); !ok || tip.ID != "rollback" {
		t.Fatalf("next: %v %v", tip, ok)
	}
	if tip, ok := Showing(home, cfg, t0.Add(time.Minute)); !ok || tip.Use != "fleet rollback api" {
		t.Fatalf("showing: %+v %v", tip, ok)
	}
	tip, ok := ForAdmiral(home, cfg, t0)
	if !ok {
		t.Fatal("admiral not offered the tip")
	}
	// The admiral relays something the user can say, not a CLI command.
	if l := AdmiralLine(tip); !strings.Contains(l, `next time, say "roll api back`) || strings.Contains(l, "fleet ") {
		t.Errorf("admiral line %q", l)
	}
	if _, ok := ForAdmiral(home, cfg, t0); ok {
		t.Fatal("admiral offered the same tip twice")
	}
	if id, err := Hide(home, "current"); err != nil || id != "rollback" {
		t.Fatalf("hide: %q %v", id, err)
	}
	if _, ok := Showing(home, cfg, t0); ok {
		t.Fatal("hidden tip still showing")
	}
	if tip, ok := Next(home, Signals{Broken: "api"}, cfg, t0.Add(time.Hour)); ok && tip.ID == "rollback" {
		t.Fatal("hidden tip came back")
	}
}

func TestUsedSkipsTip(t *testing.T) {
	home := t.TempDir()
	if err := MarkUsed(home, "deck", t0); err != nil {
		t.Fatal(err)
	}
	if err := MarkUsed(home, "ls", t0); err != nil { // not a feature: ignored
		t.Fatal(err)
	}
	ledger := `{"name":"a","leader":true}` + "\n" + `{"name":"b","sends":{"takeover":1}}` + "\n"
	if err := os.WriteFile(filepath.Join(home, "runs.jsonl"), []byte(ledger), 0o644); err != nil {
		t.Fatal(err)
	}
	u := LedgerUsed(home)
	if !u["squad"] || !u["takeover"] {
		t.Errorf("ledger used: %v", u)
	}
	if tip, _ := Next(home, Signals{OpenAsks: 4}, DefaultConfig(), t0); tip.ID == "deck" {
		t.Error("deck suggested after the user ran fleet deck")
	}
	if st := Load(home); len(st.Used) != 1 {
		t.Errorf("used: %v", st.Used)
	}
}

func TestPhoneTipOnWeb(t *testing.T) {
	home := t.TempDir()
	if tip, ok := ForWeb(home, DefaultConfig(), true, t0); !ok || tip.ID != "phone" {
		t.Fatalf("phone: %v %v", tip, ok)
	}
	_ = MarkUsed(home, "/phone", t0)
	if _, ok := ForWeb(home, DefaultConfig(), true, t0); ok {
		t.Fatal("phone tip after /phone was used")
	}
}

func TestCatalogueIsComplete(t *testing.T) {
	groups := map[string]bool{}
	for _, g := range Groups {
		groups[g] = true
	}
	seen := map[string]bool{}
	for _, tip := range Catalogue {
		if seen[tip.ID] || !groups[tip.Group] || tip.Line == "" || tip.Use == "" {
			t.Errorf("bad tip %+v", tip)
		}
		// Every tip is a request to the admiral, except the one about the
		// web page it shows on; the CLI stays out of the line.
		if (tip.Say == "") != (tip.ID == "phone") || strings.Contains(tip.Text(), "fleet ") {
			t.Errorf("tip %s: not phrased for the chat: %q", tip.ID, tip.Text())
		}
		// "tip: " + Text + " ✕" fits status-right (statusRightLen, 120)
		// with a long agent name.
		if n := len([]rune(tip.Fill("platform-gitops-2").Text())); n > 110 {
			t.Errorf("tip %s: %d runes, over the status line", tip.ID, n)
		}
		if tip.Trigger != "" && triggers[tip.Trigger] == nil {
			t.Errorf("tip %s: unknown trigger %q", tip.ID, tip.Trigger)
		}
		seen[tip.ID] = true
	}
}

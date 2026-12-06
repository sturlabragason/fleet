package fleet

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

// A reboot is simulated the way ADR-297's test plan says: the tmux server
// dies with every pane and the kernel's boot id changes.
func TestRebootMarksAgentsLostAndWakeKeepsTheirCard(t *testing.T) {
	f, _ := parkFleet(t, "[defaults]\nready_timeout = \"100ms\"\n")
	idle := true
	fakeAdm(f, nil, &idle)
	f.boot = "boot-1"
	card := &board.Card{Goal: "ship it", Result: "result.md"}
	a, err := f.SpawnWith(SpawnOpts{Card: card, Role: Role{Interactive: true}}, "p1", "res", f.Home, "")
	if err != nil {
		t.Fatal(err)
	}
	id := a.SessionID
	waitPane(t, f, "p1")
	f.Refresh()
	if b := f.Store.Load().Agents["p1"].Boot; b != "boot-1" {
		t.Fatalf("live agent not stamped with the boot id: %q", b)
	}

	// Done before the reboot, so fleet leaves it lost rather than resuming it.
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["p1"].Report = &board.Report{State: "done", At: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.T.KillServer()
	f.boot = "boot-2"
	f.Refresh()
	got := f.Store.Load().Agents["p1"]
	if got.Status != "lost" || !strings.Contains(got.LastLine, "fleet wake p1") {
		t.Fatalf("after the reboot: %s %q, want lost with a wake hint", got.Status, got.LastLine)
	}
	if _, err := f.Spawn("p1", "res", f.Home, ""); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Errorf("spawn over a lost name: %v", err)
	}

	// A new agent brings the server back; its pane vanishing in this boot
	// is gone, not lost.
	if _, err := f.Spawn("p2", "cat", f.Home, ""); err != nil {
		t.Fatal(err)
	}
	waitPane(t, f, "p2")
	f.Housekeeping = true
	f.Refresh()
	f.Refresh()
	if st := f.Store.Load().Agents["p1"].Status; st != "lost" {
		t.Fatalf("lost did not stick: %s", st)
	}
	ms, err := f.Mail().Inbox("admiral", true, 10)
	if err != nil {
		t.Fatal(err)
	}
	var told int
	for _, m := range ms {
		if strings.Contains(m.Text, "p1 (done)") {
			told++
		}
	}
	if told != 1 {
		t.Errorf("admiral told %d times about p1, want once (%+v)", told, ms)
	}
	if err := f.KillPane(f.paneOf("p2")); err != nil {
		t.Fatal(err)
	}
	f.Refresh()
	if st := f.Store.Load().Agents["p2"].Status; st != "gone" {
		t.Errorf("pane closed in this boot: %s, want gone", st)
	}

	woke, err := f.Wake("p1", false)
	if err != nil {
		t.Fatal(err)
	}
	if woke.SessionID != id || woke.Card == nil || woke.Card.Goal != "ship it" || !woke.Interactive || woke.Status == "lost" {
		t.Fatalf("woken agent lost its session, card or role: %+v", woke)
	}
	pane := waitPane(t, f, "p1")
	var out string
	for i := 0; i < 30 && !strings.Contains(out, "mode="); i++ {
		time.Sleep(100 * time.Millisecond)
		out, _ = f.T.Capture(pane, 10)
	}
	if !strings.Contains(out, "mode=resumed-"+id) {
		t.Errorf("wake did not resume the session: %q", out)
	}
}

package fleet

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

// A live tmux session without the panels side pane makes the panels tip
// fire and reach the admiral; once panels is in the side column it counts
// as used and is not suggested again (ADR-335).
func TestPanelsClosedSuggestsPanels(t *testing.T) {
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int64()), Config: "/dev/null"}
	if _, err := tc.Run("new-session", "-d", "-s", Session, "-n", "main"); err != nil {
		t.Skipf("tmux: %v", err)
	}
	t.Cleanup(func() { tc.Run("kill-server") })
	f := &Fleet{T: tc, Home: t.TempDir()}
	now := time.Now()

	if !f.panelsClosed(now) {
		t.Fatal("panels not open: want closed")
	}
	tip, ok := tips.Next(f.Home, tips.Signals{PanelsClosed: true}, tips.DefaultConfig(), now)
	if !ok || tip.ID != "panels" {
		t.Fatalf("tip %q (%v), want panels", tip.ID, ok)
	}
	line, ok := tips.ForAdmiral(f.Home, tips.DefaultConfig(), now)
	if !ok || !strings.Contains(tips.AdmiralLine(line), `say "open the panels beside you"`) {
		t.Fatalf("admiral line %q (%v)", tips.AdmiralLine(line), ok)
	}

	id, err := tc.Run("split-window", "-d", "-t", Session+":main", "-P", "-F", "#{pane_id}")
	if err != nil {
		t.Fatal(err)
	}
	id = strings.TrimSpace(id)
	for k, v := range map[string]string{"@role": wall.SideRole, "@fleet_sidepane": "panels"} {
		if err := tc.SetPaneOption(id, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if f.panelsClosed(now) {
		t.Fatal("panels shown: want open")
	}
	if tips.Load(f.Home).Used["panels"].IsZero() {
		t.Error("panels shown is not recorded as used")
	}
}

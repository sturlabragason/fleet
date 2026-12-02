package tooluse

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// ADR-260: a call keeps its action and the names of the arguments set,
// never a value, and reads back from the ledger by time.
func TestRecordRead(t *testing.T) {
	home := t.TempDir()
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	raw := json.RawMessage(`{"action":"pause","thread":"secret words","all":false,"limit":0,"x":null,"n":3}`)
	if err := Record(home, New(t0, "fleet_thread", raw, "", false)); err != nil {
		t.Fatal(err)
	}
	if err := Record(home, New(t0.Add(time.Hour), "fleet_report", nil, "a1", true)); err != nil {
		t.Fatal(err)
	}
	cs, err := Read(home, t0.Add(time.Minute))
	if err != nil || len(cs) != 1 || cs[0].Name() != "fleet_report" || cs[0].Agent != "a1" || !cs[0].Err {
		t.Fatalf("since: %+v %v", cs, err)
	}
	cs, _ = Read(home, time.Time{})
	if c := cs[0]; c.Name() != "fleet_thread.pause" || !slices.Equal(c.Args, []string{"action", "n", "thread"}) {
		t.Fatalf("first: %+v", c)
	}
	if got := Keys["who"](cs[1]); got != "agent fleet_report" {
		t.Errorf("who: %q", got)
	}
}

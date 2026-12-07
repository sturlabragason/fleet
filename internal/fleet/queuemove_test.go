package fleet

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
)

// queueOf is queued agents a, b, c, d spawned in that order, plus a
// working one that never counts as queued.
func queueOf(t *testing.T) []*board.Agent {
	t.Helper()
	t0 := time.Unix(1_800_000_000, 0)
	var as []*board.Agent
	for i, n := range []string{"a", "b", "c", "d"} {
		as = append(as, &board.Agent{Name: n, Status: string(status.Queued), Created: t0.Add(time.Duration(i) * time.Second)})
	}
	return append(as, &board.Agent{Name: "w", Status: string(status.Working), Created: t0})
}

func TestQueueMove(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, place string
		want        []string
		err         error
	}{
		{"c", "top", []string{"c", "a", "b", "d"}, nil},
		{"a", "bottom", []string{"b", "c", "d", "a"}, nil},
		{"d", "2", []string{"a", "d", "b", "c"}, nil},
		{"a", "99", []string{"b", "c", "d", "a"}, nil},
		{"d", "before b", []string{"a", "d", "b", "c"}, nil},
		{"a", "after:c", []string{"b", "c", "a", "d"}, nil},
		{"w", "top", nil, ErrNotQueued},
		{"a", "before w", nil, ErrNotQueued},
		{"a", "0", nil, nil},
		{"a", "after a", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name+" "+c.place, func(t *testing.T) {
			as := queueOf(t)
			err := moveInQueue(QueueOrder(as), c.name, c.place)
			if c.want == nil {
				if err == nil || c.err != nil && !errors.Is(err, c.err) {
					t.Fatalf("err = %v, want %v", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := queueNames(QueueOrder(as)); !slices.Equal(got, c.want) {
				t.Fatalf("order = %v, want %v", got, c.want)
			}
		})
	}
}

// A spawn after a move queues last, behind every moved agent.
func TestQueueMoveThenNewSpawnQueuesLast(t *testing.T) {
	t.Parallel()
	as := queueOf(t)
	if err := moveInQueue(QueueOrder(as), "d", "top"); err != nil {
		t.Fatal(err)
	}
	as = append(as, &board.Agent{Name: "e", Status: string(status.Queued), Created: time.Unix(1_800_000_100, 0)})
	if got, want := queueNames(QueueOrder(as)), []string{"d", "a", "b", "c", "e"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// A spawn with a place queues there, the drain starts the top one, and a
// bad place is refused before anything is spawned.
func TestSpawnPlaceAndDrainOrder(t *testing.T) {
	f := queueFleet(t, 1)
	for _, n := range []string{"a1", "a2", "a3"} {
		if _, err := f.Spawn(n, "cat", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.SpawnWith(SpawnOpts{Place: "top"}, "a4", "cat", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SpawnWith(SpawnOpts{Place: "sideways"}, "a5", "cat", "", ""); err == nil || f.IsQueued("a5") {
		t.Fatalf("bad place: err %v, queued %v", err, f.IsQueued("a5"))
	}
	if got, want := f.QueueNames(), []string{"a4", "a2", "a3"}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	if _, err := f.QueueMove("a3", "1"); err != nil {
		t.Fatal(err)
	}
	// a1 goes idle; closing it would end the socket's only session, and a
	// failed pane listing never drains. A first poll records its screen, so
	// the next one keeps idle.
	f.Refresh()
	f.Store.Update(func(b *board.Board) error { b.Agents["a1"].Status = string(status.Idle); return nil })
	f.DrainQueue, f.DrainSync = true, true
	f.Refresh()
	if st := f.Store.Load().Agents["a3"].Status; st == string(status.Queued) || f.paneOf("a3") == "" {
		t.Fatalf("a3 still queued after a slot freed; queue %v", f.QueueNames())
	}
	if got, want := f.QueueNames(), []string{"a4", "a2"}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
}

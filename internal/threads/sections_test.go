package threads

import (
	"testing"
	"time"
)

func TestPlace(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	fresh, old := now.Add(-time.Hour), now.Add(-4*24*time.Hour)
	cases := []struct {
		name  string
		th    Thread
		want  Section
		asked bool
		shown bool
	}{
		{"done is hidden", Thread{State: Done, Touched: fresh}, 0, false, false},
		{"let go is hidden", Thread{State: LetGo, Touched: fresh}, 0, false, false},
		{"paused", Thread{State: Paused, LastState: "question", Touched: fresh}, SecPaused, false, true},
		{"working beats a question", Thread{State: Active, Working: true, LastState: "question", Touched: fresh}, SecRunning, false, true},
		{"fresh question", Thread{State: Quiet, LastState: "question", Agents: []string{"a"}, Touched: fresh}, SecWaiting, false, true},
		{"blocked", Thread{State: Active, LastState: "blocked", Touched: fresh}, SecWaiting, false, true},
		{"next names the user", Thread{State: Active, Next: "Sturla reviews the page", Touched: fresh}, SecWaiting, false, true},
		{"next is a review", Thread{State: Quiet, Next: "review the diff and merge", Agents: []string{"a"}, Touched: fresh}, SecWaiting, false, true},
		{"next is the agent's own", Thread{State: Active, Next: "add the tests", Touched: fresh}, SecOpen, false, true},
		{"old ask goes quiet", Thread{State: Quiet, LastState: "question", Agents: []string{"a"}, Touched: old}, SecQuiet, true, true},
		{"quiet", Thread{State: Quiet, Agents: []string{"a"}, Stopped: "x", Touched: old}, SecQuiet, false, true},
		{"session with no report", Thread{State: Quiet, Session: "s", Touched: old}, SecHelper, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, ok := Place(c.th, now)
			if ok != c.shown {
				t.Fatalf("shown = %v, want %v", ok, c.shown)
			}
			if ok && (p.Section != c.want || p.AskedYou != c.asked) {
				t.Errorf("got %v asked=%v, want %v asked=%v", p.Section, p.AskedYou, c.want, c.asked)
			}
		})
	}
}

func TestSectionsOrder(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	v := View{Now: now, Threads: []Thread{
		{ID: "q-b", State: Quiet, Area: "b", Agents: []string{"x"}, Touched: now.Add(-50 * time.Hour)},
		{ID: "q-a", State: Quiet, Area: "a", Agents: []string{"x"}, Touched: now.Add(-60 * time.Hour)},
		{ID: "run", State: Active, Working: true, Touched: now},
		{ID: "ask", State: Quiet, LastState: "question", Agents: []string{"x"}, Touched: now.Add(-time.Hour)},
		{ID: "gone", State: Done, Touched: now},
	}}
	var got []string
	for _, p := range Sections(v) {
		got = append(got, p.ID)
	}
	want := []string{"ask", "run", "q-a", "q-b"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

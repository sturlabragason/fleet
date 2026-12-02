package ui

import (
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
)

func TestRadarCells(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	ask := &board.Report{State: "question", At: now}
	agents := []*board.Agent{
		{Name: "w1", Dir: "/r/fleet.wt/w1", Status: "working", StatusSince: old, LastChange: old},
		{Name: "q1", Dir: "/r/hub.wt/q1", Status: "idle", StatusSince: old, LastChange: old, Report: ask},
		{Name: "q2", Dir: "/r/hub", Status: "idle", StatusSince: old, LastChange: old, Report: ask},
		{Name: "c1", Dir: "/r/cold", Status: "idle", StatusSince: old, LastChange: old},
		{Name: "e1", Dir: "/r/apps", Status: "idle", StatusSince: old, LastChange: old},
	}
	touched := map[string]time.Time{"e1": now.Add(-5 * time.Minute)}
	threads := []fleet.ThreadRef{
		{ID: "t1", Area: "docs", Touched: now.Add(-30 * time.Minute)}, // thread-only area
		{ID: "t2", Area: "cold", Touched: now.Add(-time.Minute)},      // heats a live agent's area
		{ID: "t3", Area: "hub", Touched: old},                         // adds no waits
	}
	got := radarCells(agents, threads, touched, now)
	want := []radarCell{
		{area: "hub", heat: heatCold, waits: 2},
		{area: "fleet", heat: heatHot},
		{area: "apps", heat: heatWarm},
		{area: "cold", heat: heatWarm},
		{area: "docs", heat: heatCool},
	}
	if len(got) != len(want) {
		t.Fatalf("cells %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("cell %d = %+v, want %+v (all: %+v)", i, got[i], want[i], got)
		}
	}
}

func TestRadarShown(t *testing.T) {
	m := New(&fakeBE{}, t.TempDir())
	m.agents = []*board.Agent{{Name: "a", Dir: "/r/x"}, {Name: "b", Dir: "/r/x.wt/b"}}
	if m.radarShown() || m.top() != 1 {
		t.Fatal("one area shows the strip")
	}
	m.threads = []fleet.ThreadRef{{ID: "t1", Area: "docs"}}
	if !m.radarShown() {
		t.Fatal("a thread-only area did not count")
	}
	m.threads = nil
	m.agents = append(m.agents, &board.Agent{Name: "c", Dir: "/r/y"})
	if !m.radarShown() || m.top() != 2 {
		t.Fatal("two areas hide the strip")
	}
	m.key("v")
	if m.radarShown() {
		t.Fatal("v did not hide the strip")
	}
}

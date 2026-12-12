package fleet

import (
	"slices"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/todolist"
)

func TestFindDelivered(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	turn := t0.Add(time.Hour)
	old := status.Reply{Text: "earlier: see https://example.com/old", T: t0, Prompt: "a", PromptT: t0}
	reply := func(text string, at time.Time) status.Reply {
		return status.Reply{Text: text, T: at, Prompt: "b", PromptT: turn}
	}
	tests := []struct {
		name   string
		rs     []status.Reply
		list   string
		told   int
		links  []string
		ticked []string
		top    int
	}{
		{name: "new artifact url in the last reply",
			rs:    []status.Reply{old, reply("publishing", turn.Add(time.Second)), reply("Draft ready: https://pages.example/offer-3/", turn.Add(time.Minute))},
			links: []string{"https://pages.example/offer-3/"}},
		{name: "url in the stretch's narration and its last reply",
			rs:    []status.Reply{old, reply("publishing to https://pages.example/a/", turn.Add(time.Second)), reply("Ready: https://pages.example/a/", turn.Add(time.Minute))},
			links: []string{"https://pages.example/a/"}},
		{name: "url only in the turn's narration, not the last reply",
			rs: []status.Reply{old, reply("reading https://docs.example/x", turn.Add(time.Second)), reply("done thinking", turn.Add(time.Minute))}},
		{name: "url an earlier turn already gave",
			rs: []status.Reply{old, reply("still at https://example.com/old", turn.Add(time.Minute))}},
		{name: "log not caught up with the turn",
			rs: []status.Reply{old}},
		{name: "newly ticked top-level item",
			list: "- [x] goal\n- [x] draft offer\n  - [x] step\n- [ ] send", told: 1,
			ticked: []string{"draft offer"}, top: 2},
		{name: "nested ticks are no milestone",
			list: "- [ ] goal\n  - [x] step", top: 0},
		{name: "already told",
			list: "- [x] goal", told: 1, top: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, top := findDelivered(tc.rs, turn, todolist.Parse(tc.list), tc.told)
			var links []string
			for _, l := range d.Links {
				links = append(links, l.URL)
			}
			if !slices.Equal(links, tc.links) || !slices.Equal(d.Ticked, tc.ticked) || top != tc.top {
				t.Errorf("got links %q ticked %q top %d, want %q %q %d", links, d.Ticked, top, tc.links, tc.ticked, tc.top)
			}
			if d.Empty() != (len(tc.links) == 0 && len(tc.ticked) == 0) {
				t.Errorf("Empty() = %v", d.Empty())
			}
		})
	}
}

func TestUserTurnEnded(t *testing.T) {
	now := time.Now()
	user := &board.Agent{Name: "a", Interactive: true, StatusSince: now.Add(-time.Minute)}
	worker := &board.Agent{Name: "w"}
	tests := []struct {
		name       string
		a          *board.Agent
		prev, next string
		cs         []ClientSeen
		ok, onPane bool
	}{
		{name: "user's agent ends a turn, pane not shown", a: user, prev: "working", next: "idle", ok: true},
		{name: "pane open in a client", a: user, prev: "working", next: "idle", cs: []ClientSeen{{Pane: "%1", Active: now}}, ok: true, onPane: true},
		{name: "other pane open", a: user, prev: "working", next: "idle", cs: []ClientSeen{{Pane: "%2", Active: now}}, ok: true},
		{name: "not the user's", a: worker, prev: "working", next: "idle"},
		{name: "not a turn end", a: user, prev: "idle", next: "working"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := userTurnEnded(tc.a, tc.prev, tc.next, tc.cs, "%1", now)
			if ok && !n.start.Equal(tc.a.StatusSince) {
				t.Errorf("start %v, want the stretch start %v", n.start, tc.a.StatusSince)
			}
			if ok != tc.ok || n.focused != tc.onPane {
				t.Errorf("got ok %v focused %v, want %v %v", ok, n.focused, tc.ok, tc.onPane)
			}
		})
	}
}

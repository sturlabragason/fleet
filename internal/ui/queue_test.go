package ui

import (
	"errors"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/board"
)

// queueBE is fakeBE with the QueueBackend seam: it records "name place"
// for each move and fails every move when err is set.
type queueBE struct {
	fakeBE
	moves []string
	err   error
}

func (b *queueBE) QueueMove(name, place string) error {
	b.moves = append(b.moves, name+" "+place)
	return b.err
}

// The overview's < and > keys move the selected queued agent to the top or
// bottom of the spawn queue (ADR-269); anything else gets a status message.
func TestQueueMoveKeys(t *testing.T) {
	for _, tc := range []struct {
		name      string
		be        Backend
		sel, key  string
		wantMoves []string
		wantInfo  string // infoMsg the returned command yields; "" = no command
		wantMsg   string // m.msg set at once
	}{
		{name: "< to top", be: &queueBE{}, sel: "q2", key: "<",
			wantMoves: []string{"q2 top"}, wantInfo: "q2 to the top of the queue"},
		{name: "> to bottom", be: &queueBE{}, sel: "q1", key: ">",
			wantMoves: []string{"q1 bottom"}, wantInfo: "q1 to the bottom of the queue"},
		{name: "backend error", be: &queueBE{err: errors.New("boom")}, sel: "q1", key: "<",
			wantMoves: []string{"q1 top"}, wantInfo: "queue q1: boom"},
		{name: "not queued", be: &queueBE{}, sel: "w1", key: "<",
			wantMsg: "<: w1 is not queued"},
		{name: "backend cannot reorder", be: &fakeBE{}, sel: "q1", key: ">",
			wantMsg: ">: q1 is not queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			m := New(tc.be, "")
			m.Update(tea.WindowSizeMsg{Width: 150, Height: 20})
			m.setAgents([]*board.Agent{
				{Name: "w1", Profile: "fake", Status: "working", StatusSince: now},
				{Name: "q1", Profile: "fake", Status: "queued", Created: now.Add(-time.Minute), StatusSince: now},
				{Name: "q2", Profile: "fake", Status: "queued", Created: now, StatusSince: now},
			})
			m.sel = tc.sel
			m.msg = ""
			cmd := press(m, tc.key)
			var info string
			if cmd != nil {
				msg, ok := cmd().(infoMsg)
				if !ok {
					t.Fatalf("command returned %T, want infoMsg", msg)
				}
				info = string(msg)
			}
			if info != tc.wantInfo {
				t.Errorf("info = %q, want %q", info, tc.wantInfo)
			}
			if m.msg != tc.wantMsg {
				t.Errorf("msg = %q, want %q", m.msg, tc.wantMsg)
			}
			var moves []string
			if qb, ok := tc.be.(*queueBE); ok {
				moves = qb.moves
			}
			if !slices.Equal(moves, tc.wantMoves) {
				t.Errorf("moves = %v, want %v", moves, tc.wantMoves)
			}
		})
	}
}

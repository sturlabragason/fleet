package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/board"
)

// ghostTile renders one 34×6 card for status st, under the cursor or not.
func ghostTile(t *testing.T, m *Model, st string, sel bool) []string {
	t.Helper()
	a := &board.Agent{Name: "dive-" + st, Profile: "copilot", Status: st}
	m.sel = ""
	if sel {
		m.sel = a.Name
	}
	return strings.Split(ansi.Strip(m.tileSized(a, 34, 6)), "\n")
}

// In ghost the state lives in the border (ADR-342): each status draws its
// shape from the state table, at its end state.
func TestGhostTileBorders(t *testing.T) {
	zone.NewGlobal()
	m, _ := overview(200, 40, 1)
	m.SetStyle(Style{Ghost: true})
	for _, tc := range []struct {
		st                string
		sel               bool
		top, bottom, side string
	}{
		{st: "working", top: "┌                                ┐", bottom: "└                                ┘", side: " "},
		{st: "idle", top: "┌                                ┐", side: " "},
		{st: "idle", sel: true, top: "┏━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓", side: "┃"},
		{st: "waiting", top: "┏━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓", side: "┃"},
		{st: "stuck", top: "┏", side: "┃"},
		{st: "error", top: "╔════════════════════════════════╗", side: "║"},
		{st: "error", sel: true, top: "╔", side: "║"},
		{st: "parked", top: "░░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░ ░", side: "░"},
		{st: "lost", top: "┌────", bottom: "└──╴ ╶─╴  ╶──╴ ╶─╴  ╶──╴ ╶─╴  ╶──┘", side: "│"},
		{st: "unknown", top: "┌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌┐", bottom: "└╌╌╌", side: "╎"},
		{st: "no-such-status", top: "┌╌╌╌", side: "╎"},
	} {
		rows := ghostTile(t, m, tc.st, tc.sel)
		if len(rows) != 6 {
			t.Fatalf("%s: %d rows", tc.st, len(rows))
		}
		if !strings.HasPrefix(rows[0], tc.top) || !strings.HasPrefix(rows[5], tc.bottom) || !strings.HasPrefix(rows[1], tc.side) {
			t.Errorf("%s sel=%v:\n%s", tc.st, tc.sel, strings.Join(rows, "\n"))
		}
		for i, r := range rows {
			if w := ansi.StringWidth(r); w != 34 {
				t.Errorf("%s row %d is %d wide: %q", tc.st, i, w, r)
			}
		}
		phantom := strings.Contains(strings.Join(rows, "\n"), unverified)
		if want := tc.st == "unknown" || tc.st == "no-such-status"; phantom != want {
			t.Errorf("%s: UNVERIFIED shown %v, want %v", tc.st, phantom, want)
		}
	}
}

// Classic keeps today's borders byte for byte, and a live switch to ghost
// and back leaves nothing behind.
func TestClassicTileBordersUnchanged(t *testing.T) {
	zone.NewGlobal()
	m, _ := overview(200, 40, 1)
	for _, st := range []string{"working", "waiting", "error", "parked", "lost", "unknown"} {
		for _, sel := range []bool{false, true} {
			before := ghostTile(t, m, st, sel)
			m.SetStyle(Style{Ghost: true, Motion: true, Cards: true, Boot: true})
			ghostTile(t, m, st, sel)
			m.SetStyle(Style{})
			after := ghostTile(t, m, st, sel)
			corner := "╭"
			if sel {
				corner = "┏"
			}
			if strings.Join(before, "\n") != strings.Join(after, "\n") || !strings.HasPrefix(before[0], corner) ||
				strings.Contains(strings.Join(before, "\n"), unverified) {
				t.Errorf("%s sel=%v classic changed:\n%s\n--\n%s", st, sel, strings.Join(before, "\n"), strings.Join(after, "\n"))
			}
		}
	}
}

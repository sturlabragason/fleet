package fleet

import (
	"strconv"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/theme"
)

// tagNoReport sets or clears @fleet_noreport, the border's "…" mark for an
// agent that went idle mid-task without a report: "1", or "user" for the
// user's agent, drawn muted (ADR-68).
func (f *Fleet) tagNoReport(pane, tag string) {
	if tag != "" {
		f.T.SetPaneOption(pane, "@fleet_noreport", tag)
		return
	}
	f.T.UnsetPaneOption(pane, "@fleet_noreport")
}

// tagBars sets @fleet_progress, the wall border's progress bar (ADR-237),
// on each agent pane whose bar changed since it was last set.
func (f *Fleet) tagBars(as []*board.Agent, ids, tagged map[string]string) {
	for name, b := range board.Bars(as) {
		id, bar := ids[name], b.String()
		switch {
		case id == "" || bar == tagged[name]: // no pane, or unchanged
		case bar == "":
			f.T.UnsetPaneOption(id, "@fleet_progress")
		default:
			f.T.SetPaneOption(id, "@fleet_progress", bar)
		}
	}
}

// tagPane stores the status on the pane so tmux border formats can show it and
// the wall can evict and emphasise by status. since is the time the agent
// entered this status (now on a transition, the board's StatusSince on a re-sync).
func (f *Fleet) tagPane(pane, st string, since time.Time) {
	if pane == "" {
		return
	}
	f.T.SetPaneOption(pane, "@fleet_status", st)
	f.T.SetPaneOption(pane, "@fleet_status_since", strconv.FormatInt(since.UnixNano(), 10))
	f.T.SetPaneOption(pane, "@fleet_color", theme.Status(st))
	f.T.SetPaneOption(pane, "@fleet_glyph", theme.Glyph(st))
}

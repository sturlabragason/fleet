package wall

import (
	"fmt"
)

// The side pane column (ADR-261): a full-height column of side panes on the
// edge opposite the admirals, outside the wall's slots. Side panes are moved
// in and out with join-pane / break-pane like admirals, so their process
// keeps running; folding only narrows the column.

// SideRole is the @role of a side pane in the column.
const SideRole = "side"

// SideFoldedOption is the main window option set while the column is folded.
const SideFoldedOption = "@fleet_side_folded"

// ShowSide moves a pane into the side pane column, under the side panes
// already there, and re-lays the window. Focus stays where it is.
func (w *Wall) ShowSide(pane string) error {
	s, err := w.Read()
	if err != nil {
		return err
	}
	// Tagged in the same command list as the join, so no apply in between
	// reads it as a wall pane and evicts for it.
	tag := []string{"set-option", "-p", "-t", pane, "@role", SideRole}
	if index(s.Panes, pane) < 0 {
		join := []string{"join-pane", "-d", "-h", "-s", pane, "-t", s.anchor()}
		if len(s.Side) > 0 {
			join = []string{"join-pane", "-d", "-v", "-s", pane, "-t", s.Side[len(s.Side)-1]}
		}
		if _, err := w.T.Run(append(append(tag, ";"), join...)...); err != nil {
			w.T.SetPaneOption(pane, "@role", "agent")
			return fmt.Errorf("join the side pane column: %w", err)
		}
	} else if _, err := w.T.Run(tag...); err != nil {
		return fmt.Errorf("tag side pane: %w", err)
	}
	return w.Apply()
}

// HideSide moves a side pane out of the column into window win, where it
// keeps running, and gives its space back to the wall.
func (w *Wall) HideSide(pane, win string) error {
	if _, err := w.Leave(pane, "break-pane", "-d", "-s", pane, "-t", w.session()+":", "-n", win); err != nil {
		return fmt.Errorf("take the side pane out of the column: %w", err)
	}
	if err := w.T.SetPaneOption(pane, "@role", "agent"); err != nil {
		return fmt.Errorf("tag side pane: %w", err)
	}
	return w.Apply()
}

// SideFolded reports whether the side pane column is folded.
func (w *Wall) SideFolded() bool { return w.opt(SideFoldedOption) == "1" }

// FoldSide folds the side pane column to a thin strip (on) or opens it to
// full width again; the side panes keep running either way.
func (w *Wall) FoldSide(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	w.setOpt(SideFoldedOption, v)
	return w.Apply()
}

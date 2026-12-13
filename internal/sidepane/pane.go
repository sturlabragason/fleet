package sidepane

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

// Option marks a side pane's tmux pane with its view name.
const Option = "@fleet_sidepane"

// RowsOption is a side pane's fixed height, which the wall keeps (ADR-336).
const RowsOption = "@fleet_side_rows"

// Pane is an open side pane; Shown is true while it is in the side pane
// column of the main window.
type Pane struct {
	ID, Name string
	Shown    bool
}

// Window is where a side pane waits while it is out of the column.
func Window(name string) string { return "sp-" + name }

// List lists the side panes of the tmux session. A side pane still on the
// wall as a pinned tile (opened by a fleet before the column, ADR-261) is
// moved over: tagged a side pane, so the next wall apply puts it in the
// column.
func List(t *tmux.Client, session string) ([]Pane, error) {
	out, err := t.Run("list-panes", "-s", "-t", session, "-F", "#{pane_id}\t#{"+Option+"}\t#{@role}\t#{window_name}")
	if err != nil {
		return nil, fmt.Errorf("list side panes: %w", err)
	}
	var ps []Pane
	for l := range strings.Lines(out) {
		f := strings.Split(strings.TrimRight(l, "\n"), "\t")
		if len(f) != 4 || f[1] == "" {
			continue
		}
		inMain := f[3] == "main"
		if inMain && f[2] == "wall" {
			if err := t.SetPaneOption(f[0], "@role", wall.SideRole); err != nil {
				return nil, fmt.Errorf("move side pane %s to the column: %w", f[1], err)
			}
			t.UnsetPaneOption(f[0], "@fleet_pin")
			f[2] = wall.SideRole
		}
		ps = append(ps, Pane{ID: f[0], Name: f[1], Shown: inMain && f[2] == wall.SideRole})
	}
	return ps, nil
}

func find(t *tmux.Client, session, name string) (Pane, bool, error) {
	ps, err := List(t, session)
	for _, p := range ps {
		if p.Name == name {
			return p, true, err
		}
	}
	return Pane{}, false, err
}

// Show puts the view in the side pane column on the edge opposite the
// admirals (ADR-261), starting its pane (`exe sidepane run <name>`) if it is
// not running. Focus stays where it is.
// A config error is returned here, since the pane would exit with it; a
// later exit stays on the tile (remain-on-exit) with its error.
func Show(t *tmux.Client, w *wall.Wall, session, exe, name string) (string, error) {
	v, err := Lookup(name)
	if err != nil {
		return "", err
	}
	if _, err := LoadConfig(v); err != nil {
		return "", err
	}
	p, ok, err := find(t, session, name)
	if err != nil {
		return "", err
	}
	if ok && p.Shown {
		return "side pane " + name + " is already shown", nil
	}
	if !ok {
		id, err := t.SpawnKeep(session, Window(name), "", nil, tools.ShellCommand([]string{exe, "sidepane", "run", name}))
		if err != nil {
			return "", fmt.Errorf("start side pane %s: %w", name, err)
		}
		p.ID = strings.TrimSpace(id)
		opts := map[string]string{Option: name, "@fleet_glyph": "▤ " + name}
		if v.Height > 0 {
			opts[RowsOption] = strconv.Itoa(v.Height)
		}
		for k, v := range opts {
			if err := t.SetPaneOption(p.ID, k, v); err != nil {
				return "", fmt.Errorf("tag side pane %s: %w", name, err)
			}
		}
	}
	if err := w.ShowSide(p.ID); err != nil {
		return "", fmt.Errorf("show side pane %s: %w", name, err)
	}
	return "side pane " + name + " shown", nil
}

// Hide takes the view out of the column; its pane keeps running in its window.
func Hide(t *tmux.Client, w *wall.Wall, session, name string) (string, error) {
	p, ok, err := find(t, session, name)
	if err != nil || !ok || !p.Shown {
		return "side pane " + name + " is not shown", err
	}
	return "side pane " + name + " hidden in window " + Window(name), w.HideSide(p.ID, Window(name))
}

// Toggle hides the view when it is on the wall, else shows it.
func Toggle(t *tmux.Client, w *wall.Wall, session, exe, name string) (string, error) {
	p, ok, err := find(t, session, name)
	if err != nil {
		return "", err
	}
	if ok && p.Shown {
		return Hide(t, w, session, name)
	}
	return Show(t, w, session, exe, name)
}

// Close stops the view's pane and re-lays the wall.
func Close(t *tmux.Client, w *wall.Wall, session, name string) (string, error) {
	p, ok, err := find(t, session, name)
	if err != nil || !ok {
		return "side pane " + name + " is not open", err
	}
	if _, err := t.Run("kill-pane", "-t", p.ID); err != nil {
		return "", fmt.Errorf("close side pane %s: %w", name, err)
	}
	if p.Shown {
		if err := w.Apply(); err != nil {
			return "", fmt.Errorf("re-lay the wall: %w", err)
		}
	}
	return "side pane " + name + " closed", nil
}

// Usage is the CLI's usage line.
const Usage = "usage: fleet sidepane [ls] | open|close|toggle <name> | fold|unfold|fold-toggle"

// Fold folds the side pane column to a thin strip (on) or opens it again;
// the side panes keep running. toggle flips it and ignores on.
func Fold(w *wall.Wall, on, toggle bool) (string, error) {
	if toggle {
		on = !w.SideFolded()
	}
	if err := w.FoldSide(on); err != nil {
		return "", fmt.Errorf("fold the side pane column: %w", err)
	}
	if on {
		return "side pane column folded", nil
	}
	return "side pane column open", nil
}

// Do runs open, close or toggle on the view called name, or folds the
// column (fold, unfold, fold-toggle; no name), for the CLI and fleet_wall.
func Do(t *tmux.Client, w *wall.Wall, session, exe, verb, name string) (string, error) {
	switch verb {
	case "fold", "unfold", "fold-toggle":
		return Fold(w, verb == "fold", verb == "fold-toggle")
	case "open":
		return Show(t, w, session, exe, name)
	case "close":
		return Close(t, w, session, name)
	case "toggle":
		return Toggle(t, w, session, exe, name)
	}
	return "", errors.New(Usage)
}

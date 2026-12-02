package sidepane

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

// Option marks a side pane's tmux pane with its view name.
const Option = "@fleet_sidepane"

// Pane is an open side pane.
type Pane struct {
	ID, Name string
	OnWall   bool
}

// Window is where a side pane waits while it is off the wall.
func Window(name string) string { return "sp-" + name }

// List lists the side panes of the tmux session.
func List(t *tmux.Client, session string) ([]Pane, error) {
	out, err := t.Run("list-panes", "-s", "-t", session, "-F", "#{pane_id}\t#{"+Option+"}\t#{@role}")
	if err != nil {
		return nil, fmt.Errorf("list side panes: %w", err)
	}
	var ps []Pane
	for l := range strings.Lines(out) {
		f := strings.Split(strings.TrimRight(l, "\n"), "\t")
		if len(f) == 3 && f[1] != "" {
			ps = append(ps, Pane{ID: f[0], Name: f[1], OnWall: f[2] == "wall"})
		}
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

// Show puts the view on the wall as a pinned tile, starting its pane
// (`exe sidepane run <name>`) if it is not running. Focus stays where it is.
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
	if ok && p.OnWall {
		return "side pane " + name + " is already on the wall", nil
	}
	if !ok {
		id, err := t.SpawnKeep(session, Window(name), "", nil, tools.ShellCommand([]string{exe, "sidepane", "run", name}))
		if err != nil {
			return "", fmt.Errorf("start side pane %s: %w", name, err)
		}
		p.ID = strings.TrimSpace(id)
		for k, v := range map[string]string{Option: name, "@fleet_pin": "1", "@fleet_glyph": "▤ " + name} {
			if err := t.SetPaneOption(p.ID, k, v); err != nil {
				return "", fmt.Errorf("tag side pane %s: %w", name, err)
			}
		}
	}
	w.KeepFocus = true
	placed, err := w.Place(p.ID)
	if err != nil {
		return "", fmt.Errorf("place side pane %s: %w", name, err)
	}
	if !placed {
		return wall.FullMsg + " · side pane " + name + " waits in window " + Window(name), nil
	}
	return "side pane " + name + " on the wall", nil
}

// Hide takes the view off the wall; its pane keeps running in its window.
func Hide(t *tmux.Client, w *wall.Wall, session, name string) (string, error) {
	p, ok, err := find(t, session, name)
	if err != nil || !ok || !p.OnWall {
		return "side pane " + name + " is not on the wall", err
	}
	return "side pane " + name + " off the wall", w.Hide(p.ID)
}

// Toggle hides the view when it is on the wall, else shows it.
func Toggle(t *tmux.Client, w *wall.Wall, session, exe, name string) (string, error) {
	p, ok, err := find(t, session, name)
	if err != nil {
		return "", err
	}
	if ok && p.OnWall {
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
	if p.OnWall {
		if err := w.Apply(); err != nil {
			return "", fmt.Errorf("re-lay the wall: %w", err)
		}
	}
	return "side pane " + name + " closed", nil
}

// Usage is the CLI's usage line.
const Usage = "usage: fleet sidepane [ls] | open|close|toggle <name>"

// Do runs open, close or toggle on the view called name, for the CLI and
// fleet_wall.
func Do(t *tmux.Client, w *wall.Wall, session, exe, verb, name string) (string, error) {
	switch verb {
	case "open":
		return Show(t, w, session, exe, name)
	case "close":
		return Close(t, w, session, name)
	case "toggle":
		return Toggle(t, w, session, exe, name)
	}
	return "", errors.New(Usage)
}

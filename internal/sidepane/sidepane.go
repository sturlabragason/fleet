// Package sidepane is fleet's TUI artifacts (ADR-261): live, read-only views
// of local data that run as `fleet sidepane run <name>` in a pinned wall
// tile beside the admiral column. Views are compiled in, the built-in board
// view and any an extension registers; nothing an agent or the admiral
// passes is run as a command.
package sidepane

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Config is one [sidepanes.<name>] section.
type Config struct {
	Every  time.Duration // refresh interval
	Filter []string      // filter words, for a view with a CheckFilter
}

// Req is what one render of a view gets.
type Req struct {
	Config
	Home  string // the fleet home
	Now   time.Time
	Width int    // pane columns
	Sel   string // the selected row's ID, "" for none, so a view can open that row up
	// Pressed is the target being activated, until its activation returns,
	// so a view can show at once what the key or click is doing.
	Pressed string
}

// Row is one line of a view's body. Target, when set, is what activating
// the row does (ADR-287, panels.ParseTarget). Buttons follow Text on the
// same line, each clicked on its own. Keys are the row's own shortcuts
// while it is selected; they win over the view's Keys (ADR-295). ID names
// the row so the selection follows it when rows above it come and go;
// Target when empty. Tail follows the buttons (a label after its key, a
// box's right edge); Plain drops the ↗ after a row with a target.
type Row struct {
	Text, Target, ID string
	Buttons          []Button
	Tail             string
	Keys             map[byte]string
	Plain            bool
}

// Button is a clickable label drawn as [Label]; a click on it activates
// Target. On draws it pressed, as does a Target being activated.
type Button struct {
	Label, Target string
	On            bool
}

// View is a compiled-in renderer.
type View struct {
	Name, Title string
	Line        string // what it shows, for `fleet sidepane ls`
	Defaults    Config
	// Render draws the body. It only reads.
	Render func(ctx context.Context, r Req) (string, error)
	// Rows, when set instead of Render, draws the body as rows, some with a
	// target the user can click or select and activate.
	Rows func(ctx context.Context, r Req) ([]Row, error)
	// Keys are single-key shortcuts: a key press activates its target.
	Keys map[byte]string
	// CheckFilter vets [sidepanes.<name>] filter; nil means the view takes
	// none and a filter is an error.
	CheckFilter func(words []string) error
	// Height is the tile's fixed height in rows, title included, when it
	// shares the column; 0 takes an equal share (ADR-336).
	Height int
}

var views = []View{boardView, panelsView, pomodoroView, todosView}

// Register adds a view (DESIGN §15 Extensions): an extension calls it from
// init. A second view with a taken name panics, at start-up.
func Register(v View) {
	if slices.ContainsFunc(views, func(o View) bool { return o.Name == v.Name }) {
		panic("sidepane: view " + v.Name + " registered twice")
	}
	views = append(views, v)
}

// Views is every view, in `ls` order: built-in first, then registered.
func Views() []View { return slices.Clone(views) }

// Lookup returns the view called name.
func Lookup(name string) (View, error) {
	i := slices.IndexFunc(views, func(v View) bool { return v.Name == name })
	if i < 0 {
		names := make([]string, len(views))
		for j, v := range views {
			names[j] = v.Name
		}
		return View{}, fmt.Errorf("no side pane %q (views: %s)", name, strings.Join(names, ", "))
	}
	return views[i], nil
}

// rows draws the body as rows, from Rows or Render's lines.
func (v View) rows(ctx context.Context, r Req) ([]Row, error) {
	if v.Rows != nil {
		return v.Rows(ctx, r)
	}
	body, err := v.Render(ctx, r)
	if err != nil {
		return nil, err
	}
	return textRows(body), nil
}

// textRows is body's lines as rows with no target; none for "".
func textRows(body string) []Row {
	var rows []Row
	for l := range strings.Lines(body) {
		rows = append(rows, Row{Text: strings.TrimSuffix(l, "\n")})
	}
	return rows
}

// checkFilter runs v's filter check, refusing a filter for a view without one.
func (v View) checkFilter(words []string) error {
	if len(words) == 0 {
		return nil
	}
	if v.CheckFilter == nil {
		return errors.New("view " + v.Name + " takes no filter")
	}
	return v.CheckFilter(words)
}

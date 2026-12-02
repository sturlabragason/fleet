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
	Width int // pane columns
}

// View is a compiled-in renderer.
type View struct {
	Name, Title string
	Line        string // what it shows, for `fleet sidepane ls`
	Defaults    Config
	// Render draws the body. It only reads.
	Render func(ctx context.Context, r Req) (string, error)
	// CheckFilter vets [sidepanes.<name>] filter; nil means the view takes
	// none and a filter is an error.
	CheckFilter func(words []string) error
}

var views = []View{boardView, panelsView}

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

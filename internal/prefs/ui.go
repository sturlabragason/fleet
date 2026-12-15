package prefs

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/theme"
)

// Styles for [ui] style (ADR-342). Classic is the default and is today's
// overview unchanged.
const (
	StyleClassic = "classic"
	StyleGhost   = "ghost"
)

// UI is the [ui] section: the ghost look's master switch and one switch per
// moving part under it (ADR-342). The sub-switches default to on, so turning
// the style on turns on the whole look; with style = "classic" none of them
// does anything.
type UI struct {
	Ghost bool // style = "ghost"
	// Theme is [ui] theme, the palette the ghost style draws in; "" keeps
	// [defaults] theme.
	Theme  string
	Motion bool // motion = false: the ghost look without transitions
	Cards  bool // title_cards = false: no kinetic LANDED/BLOCKED/QUOTA cards
	Boot   bool // boot = false: no jack-in boot when the overview starts
}

// UIKeys maps the names `fleet ui <name> on|off` takes to their [ui] keys.
var UIKeys = map[string]string{"motion": "motion", "cards": "title_cards", "boot": "boot"}

// DefaultUI is [ui] when the section is missing: classic, every sub-switch on.
func DefaultUI() UI { return UI{Motion: true, Cards: true, Boot: true} }

// UI is the [ui] section (ADR-342).
func (p *Prefs) UI() UI {
	if p == nil {
		return DefaultUI()
	}
	return p.ui
}

// Theme is the TUI palette name (ADR-55): while the ghost style is on,
// [ui] theme, or Netdive when it is unset; else [defaults] theme. "" = the
// default palette; the name is validated by theme.Load at start-up.
func (p *Prefs) Theme() string {
	switch {
	case p == nil:
		return ""
	case p.ui.Ghost && p.ui.Theme != "":
		return p.ui.Theme
	case p.ui.Ghost:
		return theme.DefaultGhost
	}
	return p.theme
}

func applyUI(sec map[string]conf.Value, path string) (UI, error) {
	u := DefaultUI()
	switch s := strings.ToLower(strings.TrimSpace(conf.Str(sec, "style"))); s {
	case "", StyleClassic:
	case StyleGhost:
		u.Ghost = true
	default:
		return u, fmt.Errorf("%s: [ui] style %q: want %q or %q", path, s, StyleClassic, StyleGhost)
	}
	u.Theme = strings.ToLower(strings.TrimSpace(conf.Str(sec, "theme")))
	for v, key := range map[*bool]string{&u.Motion: "motion", &u.Cards: "title_cards", &u.Boot: "boot"} {
		if b, ok := conf.Bool(sec, key); ok {
			*v = b
		}
	}
	return u, nil
}

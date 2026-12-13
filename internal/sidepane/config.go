package sidepane

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// LoadConfig is the view's defaults overlaid with [sidepanes.<name>]
// (ADR-261): every = refresh interval, filter = filter words for a view
// that takes them. A filter the view refuses is an error.
func LoadConfig(v View) (Config, error) {
	c := v.Defaults
	path := prefs.Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["sidepanes."+v.Name]
	if e, ok := conf.Dur(sec, "every"); ok && e > 0 {
		c.Every = e
	}
	if f := strings.Fields(conf.Str(sec, "filter")); len(f) > 0 {
		c.Filter = f
	}
	if err := v.checkFilter(c.Filter); err != nil {
		return c, fmt.Errorf("%s [sidepanes.%s]: %w", path, v.Name, err)
	}
	return c, nil
}

// DefaultOpen is the views `fleet up` puts in the side column when it
// starts the main window (ADR-335): [sidepanes] open, a space-separated
// list, by default the panels view with the For-you feed; "off" or ""
// opens none. An unreadable config opens the default.
func DefaultOpen() []string {
	d, err := conf.ParseFile(prefs.Path())
	if err != nil {
		return []string{PanelsView}
	}
	if _, ok := d["sidepanes"]["open"]; !ok {
		return []string{PanelsView}
	}
	s := conf.Str(d["sidepanes"], "open")
	if strings.TrimSpace(s) == "off" {
		return nil
	}
	return strings.Fields(s)
}

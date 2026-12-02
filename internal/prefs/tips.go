package prefs

import (
	"fmt"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/tips"
)

// LoadTips reads [tips] (ADR-259): enabled = false turns tips off, every is
// the least time between two tips, show how long one stays up. A missing
// file or section is the default.
func LoadTips() (tips.Config, error) {
	c := tips.DefaultConfig()
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["tips"]
	if v, ok := conf.Bool(sec, "enabled"); ok {
		c.Off = !v
	}
	if v, ok := conf.Dur(sec, "every"); ok && v > 0 {
		c.Every = v
	}
	if v, ok := conf.Dur(sec, "show"); ok && v > 0 {
		c.Show = v
	}
	return c, nil
}

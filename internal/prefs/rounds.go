package prefs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/rounds"
)

// LoadRounds reads [rounds] (ADR-291): times (daily rounds, "09:00,15:00"
// or a list), weekly ("Mon 08:00"), trial_until ("2026-12-11") and
// page_days (7). Each part is off when its line is missing or empty.
func LoadRounds() (rounds.Config, error) {
	var c rounds.Config
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	sec := d["rounds"]
	times := conf.Str(sec, "times")
	if l := conf.List(sec, "times"); l != nil {
		times = strings.Join(l, ",")
	}
	var errs []error
	c.Times, err = rounds.ParseTimes(times)
	errs = append(errs, err)
	c.Weekly, err = rounds.ParseWeekly(conf.Str(sec, "weekly"))
	errs = append(errs, err)
	c.TrialUntil, err = rounds.ParseDate(conf.Str(sec, "trial_until"))
	errs = append(errs, err)
	if s := strings.TrimSpace(conf.Str(sec, "page_days")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("page_days %q: want a whole number of days", s))
		} else {
			c.PageDays = n
		}
	}
	if err := errors.Join(errs...); err != nil {
		return c, fmt.Errorf("%s [rounds]: %w", path, err)
	}
	return c, nil
}

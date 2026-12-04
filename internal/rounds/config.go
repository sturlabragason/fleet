// Package rounds holds the user's decisions to a timetable (ADR-291): asks
// that are not urgent reach the user together in a round at set times, a
// Monday list per context shows the calls agents made on their own, a trial
// compares time on pages and asks per day before and after, and decide pages
// nobody answered for a week are deleted while their cards stay on the
// deck. One systemd timer runs `fleet rounds tick`; Due says what is due.
// Each part is one config line under [rounds] and off when it is empty.
package rounds

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Config is [rounds]. Zero values are off.
type Config struct {
	Times      []Clock   // times = "09:00,15:00": daily rounds
	Weekly     Weekly    // weekly = "Mon 08:00": the list of agents' own calls
	TrialUntil time.Time // trial_until = "2026-12-11": the day the trial is compared, local
	PageDays   int       // page_days = 7: delete decide pages unanswered this long
}

// Clock is a time of day, local.
type Clock struct{ H, M int }

// Weekly is a weekday and a time of day.
type Weekly struct {
	Day time.Weekday
	At  Clock
	On  bool
}

// On reports whether any part is switched on.
func (c Config) On() bool {
	return len(c.Times) > 0 || c.Weekly.On || !c.TrialUntil.IsZero() || c.PageDays > 0
}

// String is "09:00".
func (k Clock) String() string { return fmt.Sprintf("%02d:%02d", k.H, k.M) }

// ParseClock reads "9:00" or "09:00".
func ParseClock(s string) (Clock, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return Clock{}, fmt.Errorf("%q: want HH:MM", s)
	}
	return Clock{hh, mm}, nil
}

// ParseTimes reads "09:00,15:00"; "" is none.
func ParseTimes(s string) ([]Clock, error) {
	var out []Clock
	for f := range strings.SplitSeq(s, ",") {
		if strings.TrimSpace(f) == "" {
			continue
		}
		k, err := ParseClock(f)
		if err != nil {
			return nil, fmt.Errorf("times: %w", err)
		}
		out = append(out, k)
	}
	return out, nil
}

// ParseWeekly reads "Mon 08:00"; "" is off.
func ParseWeekly(s string) (Weekly, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Weekly{}, nil
	}
	d, t, ok := strings.Cut(s, " ")
	k, err := ParseClock(t)
	if !ok || err != nil {
		return Weekly{}, fmt.Errorf("weekly %q: want e.g. Mon 08:00", s)
	}
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if strings.EqualFold(d, wd.String()[:3]) || strings.EqualFold(d, wd.String()) {
			return Weekly{Day: wd, At: k, On: true}, nil
		}
	}
	return Weekly{}, fmt.Errorf("weekly %q: unknown day %q", s, d)
}

// ParseDate reads "2026-12-11" as local midnight; "" is zero.
func ParseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation(time.DateOnly, s, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("trial_until %q: want YYYY-MM-DD", s)
	}
	return t, nil
}

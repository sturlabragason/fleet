package schedule

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/selfexe"
)

// Check refuses a route name unsafe in a unit file or too long for its
// agents' names (32 characters with -MMDD-HHMM added) and, for a non-empty
// spec, a calendar that never fires or fires inside quiet hours. It returns
// spec's next firing (zero for "").
func Check(ctx context.Context, route, spec string) (time.Time, error) {
	if !routes.ValidName(route) || len(route) > 22 {
		return time.Time{}, fmt.Errorf("route name %q: a scheduled route needs lowercase letters, digits, - and _, at most 22 characters", route)
	}
	if spec == "" {
		return time.Time{}, nil
	}
	e, err := Elapses(ctx, spec, time.Time{}, 200)
	if err != nil {
		return time.Time{}, err
	}
	if len(e) == 0 {
		return time.Time{}, fmt.Errorf("calendar %q never fires", spec)
	}
	for _, t := range e {
		if Quiet(t.Local()) {
			return time.Time{}, fmt.Errorf("calendar %q fires at %s, inside quiet hours (%02d:00-%02d:00), where a timer run is skipped", spec, t.Local().Format("Mon 15:04"), QuietFrom, QuietTo)
		}
	}
	return e[0], nil
}

// Set stores spec on route and writes and starts its timer, or with ""
// stops and removes the timer and clears the field (ADR-211). Check spec
// first. fleet schedule add/rm and fleet_route set both come here.
func Set(ctx context.Context, home, route, spec string, now time.Time) error {
	if spec == "" {
		if err := Uninstall(ctx, route); err != nil {
			return err
		}
		return routes.SetSchedule(home, route, "", now)
	}
	if _, err := routes.Get(home, route); err != nil {
		return err
	}
	exe, err := selfexe.Path()
	if err != nil {
		return fmt.Errorf("find the fleet binary: %w", err)
	}
	if err := routes.SetSchedule(home, route, spec, now); err != nil {
		return err
	}
	if err := Install(ctx, route, spec, exe, os.Getenv("FLEET_HOME")); err != nil {
		return fmt.Errorf("route %s scheduled, but its timer is not running: %w", route, err)
	}
	return nil
}

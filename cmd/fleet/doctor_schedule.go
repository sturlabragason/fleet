package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/schedule"
)

// lingerDir is where systemd-logind marks users whose user manager, and so
// their timers, keeps running after they log out. A var for tests.
var lingerDir = "/var/lib/systemd/linger"

// lingerOff reports that systemd keeps linger files and name has none: the
// user's timers stop at logout and fire again only at the next login. No
// linger dir (no systemd-logind) is not reported.
func lingerOff(dir, name string) bool {
	if name == "" {
		return false
	}
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, name))
	return errors.Is(err, fs.ErrNotExist)
}

// checkSchedules is one line on the scheduled routes (ADR-211): each timer
// runs, no due run is missing, skipped or failed, and the timers keep
// running after logout (linger). No schedules, no line.
func checkSchedules(ctx context.Context, home string) (doctorCheck, bool) {
	rs, err := routes.Load(home)
	if err != nil {
		return doctorCheck{}, false // checkConfig's neighbours report a broken routes file
	}
	es, _ := schedule.Read(home)
	now := time.Now()
	ss := schedule.Statuses(ctx, rs, es, now)
	if len(ss) == 0 {
		return doctorCheck{}, false
	}
	var bad []string
	for _, s := range ss {
		if p := s.Problem(now); p != "" {
			bad = append(bad, s.Route+": "+p)
		}
	}
	fix := `fleet schedule ls; a missing or stopped timer: fleet schedule add <route> "<calendar>"; a missed run: fleet schedule run <route>`
	if u, err := user.Current(); err == nil && lingerOff(lingerDir, u.Username) {
		bad = append(bad, "linger is off, so timers stop while you are logged out")
		fix = "loginctl enable-linger " + u.Username + "; " + fix
	}
	if len(bad) == 0 {
		return doctorCheck{Name: "schedules", Level: levelOK, Detail: fmt.Sprintf("%d scheduled routes, timers running, no missed run", len(ss))}, true
	}
	return doctorCheck{Name: "schedules", Level: levelWarn, Detail: strings.Join(bad, "; "), Fix: fix}, true
}

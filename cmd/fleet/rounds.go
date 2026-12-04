package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/rounds"
	"github.com/sturlabragason/fleet/internal/schedule"
	"github.com/sturlabragason/fleet/internal/selfexe"
)

const roundsUsage = `usage: fleet rounds [status] | tick | run <trial-start|sweep|trial|round|weekly> [--dry-run] | install | uninstall`

// roundsUnit is the one timer every part runs from (ADR-291): every quarter
// hour it asks Due what is due, so changing [rounds] needs no reinstall.
const roundsUnit = "fleet-rounds"

var roundsTimer = schedule.Timer{
	Unit: roundsUnit, What: "fleet rounds: decision rounds, Monday list, trial, page expiry",
	By: "fleet rounds install (ADR-291); fleet rounds uninstall", Args: []string{"rounds", "tick"},
}

const roundsCalendar = "*:0/15"

// roundsCmds are fleet rounds' subcommands.
var roundsCmds = map[string]func(ctx context.Context, f *fleet.Fleet, args []string) error{
	"status":    roundsStatus,
	"tick":      roundsTick,
	"run":       roundsRun,
	"install":   roundsInstall,
	"uninstall": roundsUninstall,
}

func cmdRounds(f *fleet.Fleet, args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	h := roundsCmds[args[0]]
	if h == nil {
		return errors.New(roundsUsage)
	}
	return h(context.Background(), f, args[1:])
}

func roundsStatus(ctx context.Context, f *fleet.Fleet, _ []string) error {
	c, err := prefs.LoadRounds()
	if err != nil {
		return err
	}
	st, err := rounds.LoadState(f.Home)
	if err != nil {
		return err
	}
	now := time.Now()
	timer, _ := schedule.UnitState(ctx, roundsUnit)
	fmt.Printf("timer %s: %s\n", roundsUnit, timer)
	fmt.Println("rounds:    " + onOff(len(c.Times) > 0, func() string {
		return "next " + rounds.NextDaily(c.Times, now).Format(schedule.TimeFmt)
	}))
	fmt.Println("weekly:    " + onOff(c.Weekly.On, func() string {
		return "next " + rounds.NextWeekly(c.Weekly, now).Format(schedule.TimeFmt)
	}))
	fmt.Println("trial:     " + onOff(!c.TrialUntil.IsZero(), func() string { return trialLine(c, st) }))
	fmt.Println("page_days: " + onOff(c.PageDays > 0, func() string {
		return fmt.Sprintf("decide pages unanswered %d days are deleted", c.PageDays)
	}))
	if c.On() && timer != "active" {
		fmt.Println("the timer is not running: fleet rounds install")
	}
	return nil
}

func onOff(on bool, s func() string) string {
	if !on {
		return "off"
	}
	return s()
}

func trialLine(c rounds.Config, st rounds.State) string {
	t := st.Trial
	switch {
	case t == nil:
		return "baseline at the next tick; compared " + rounds.TrialAt(c).Format(schedule.TimeFmt)
	case t.Result != nil:
		return "compared: " + t.Page
	}
	b := t.Baseline
	return fmt.Sprintf("since %s, compared %s; baseline a day: %.1f asks, %.1f page opens, %.1f answers, %.0f min on pages",
		t.Start.Format(schedule.TimeFmt), rounds.TrialAt(c).Format(schedule.TimeFmt),
		b.PerDay(float64(b.Asks)), b.PerDay(float64(b.Opens)), b.PerDay(float64(b.Answers)), b.PerDay(b.PageMinutes))
}

// roundsTick runs what is due; the timer calls it every quarter hour.
func roundsTick(ctx context.Context, f *fleet.Fleet, args []string) error {
	if len(args) > 0 {
		return errors.New(roundsUsage)
	}
	return roundsDo(ctx, f, func(c rounds.Config, st rounds.State, now time.Time) []rounds.Job {
		return rounds.Due(c, st, now)
	}, false, false)
}

// roundsRun runs one job now, whatever its time; it records no slot, so
// the timetable stays as it was.
func roundsRun(ctx context.Context, f *fleet.Fleet, args []string) error {
	dry := len(args) == 2 && args[1] == "--dry-run"
	if len(args) != 1 && !dry || roundsJobs[args[0]] == nil {
		return errors.New(roundsUsage)
	}
	return roundsDo(ctx, f, func(rounds.Config, rounds.State, time.Time) []rounds.Job {
		return []rounds.Job{{Name: args[0], Slot: time.Now()}}
	}, true, dry)
}

// roundsDo holds the rounds lock and runs jobs in order, saving the state
// after each, so a failure later in the tick keeps what earlier jobs did.
func roundsDo(ctx context.Context, f *fleet.Fleet, pick func(rounds.Config, rounds.State, time.Time) []rounds.Job, manual, dry bool) error {
	c, err := prefs.LoadRounds()
	if err != nil {
		return err
	}
	unlock, ok, err := rounds.Lock(f.Home)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	st, err := rounds.LoadState(f.Home)
	if err != nil {
		return err
	}
	log := logx.For("rounds")
	var errs []error
	for _, j := range pick(c, st, time.Now()) {
		r := roundRun{ctx: ctx, f: f, c: c, st: &st, job: j, dry: dry}
		if j.Stale {
			log.Info("slot missed, skipped", "job", j.Name, "slot", j.Slot)
		} else if err := roundsJobs[j.Name](r); err != nil {
			log.Warn("job failed; tried again at the next tick", "job", j.Name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", j.Name, err))
			continue
		}
		if dry {
			continue
		}
		if !manual {
			st.Last = setSlot(st.Last, j.Name, j.Slot)
		}
		if err := rounds.SaveState(f.Home, st); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(errs...)
}

func setSlot(m map[string]time.Time, job string, t time.Time) map[string]time.Time {
	if m == nil {
		m = map[string]time.Time{}
	}
	m[job] = t
	return m
}

func roundsInstall(ctx context.Context, f *fleet.Fleet, args []string) error {
	if len(args) > 0 {
		return errors.New(roundsUsage)
	}
	exe, err := selfexe.Path()
	if err != nil {
		return fmt.Errorf("own path: %w", err)
	}
	if err := schedule.InstallTimer(ctx, roundsTimer, roundsCalendar, exe, os.Getenv("FLEET_HOME")); err != nil {
		return err
	}
	fmt.Printf("timer %s runs fleet rounds tick every 15 minutes; [rounds] in config.toml says what it does\n", roundsUnit)
	return nil
}

func roundsUninstall(ctx context.Context, f *fleet.Fleet, args []string) error {
	if len(args) > 0 {
		return errors.New(roundsUsage)
	}
	return schedule.UninstallTimer(ctx, roundsUnit)
}

// firstURL is the first https URL in artifact's output.
func firstURL(out string) string {
	for w := range strings.FieldsSeq(out) {
		if strings.HasPrefix(w, "https://") {
			return w
		}
	}
	return ""
}

package timew

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// The timer (ADR-301) starts and stops the user's timewarrior timer for
// `fleet timer` and the admiral's fleet_wall action=timer. Fleet parses
// the words and the time; the writing is done by a helper: timew itself
// by default (`start <time> <tag>...`, `stop <time>`), or the script
// [integrations.timer] path names, which owns the tag convention and takes
// `start <tag>... --at <time>` and `stop --at <time>`. Status is read here
// with timew export.

// HelperSpec is the program a timer start or stop runs: $FLEET_TIMER,
// then [integrations.timer] path, then timew on PATH.
var HelperSpec = companion.Register(companion.Spec{
	Name:    "timer",
	Bins:    []string{"timew"},
	Env:     []string{"FLEET_TIMER"},
	Feature: "fleet timer start and stop (fleet_wall action=timer)",
	Hint:    "install timewarrior, or point [integrations.timer] path at a helper that takes start <tag>... --at <time> and stop --at <time>",
})

// TimerUsage is the timer's argument, for errors and the CLI usage.
const TimerUsage = "start <tag>... [N min ago|HH:MM] | stop [N min ago|HH:MM] | status"

// ErrTimer is a timer call the words don't make.
var ErrTimer = errors.New("timer: " + TimerUsage)

// TimerOp is one parsed timer call.
type TimerOp struct {
	Verb string // start, stop or status
	Tags []string
	At   time.Time
}

var (
	agoRe   = regexp.MustCompile(`^(\d+)(m|min|mins|minute|minutes|h|hr|hrs|hour|hours)?$`)
	clockRe = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)
)

// ParseTimer reads the words after `timer`: a verb, tags for start, and
// an optional time at the end ("5 min ago", "5m ago", "at 14:05", "14:05",
// today). A time after now, or a tag that timew would read as a flag or a
// hint (-x, :x), is refused.
func ParseTimer(words []string, now time.Time) (TimerOp, error) {
	if len(words) == 0 {
		return TimerOp{Verb: "status", At: now}, nil
	}
	op := TimerOp{Verb: words[0], At: now}
	rest, at, err := trailingTime(words[1:], now)
	if err != nil {
		return op, err
	}
	op.At = at
	switch op.Verb {
	case "status":
		if len(words) > 1 {
			return op, ErrTimer
		}
	case "stop":
		if len(rest) > 0 {
			return op, fmt.Errorf("timer stop takes only a time, not %q: %w", strings.Join(rest, " "), ErrTimer)
		}
	case "start":
		if len(rest) == 0 {
			return op, fmt.Errorf("timer start needs a tag: %w", ErrTimer)
		}
		for _, t := range rest {
			if strings.HasPrefix(t, "-") || strings.HasPrefix(t, ":") {
				return op, fmt.Errorf("timer: tag %q may not start with a dash or a colon", t)
			}
		}
		op.Tags = rest
	default:
		return op, ErrTimer
	}
	return op, nil
}

// trailingTime takes a time off the end of words: "N unit ago", "Nunit
// ago", "[at] HH:MM". With none it is now.
func trailingTime(words []string, now time.Time) ([]string, time.Time, error) {
	n := len(words)
	if n > 0 && words[n-1] == "ago" {
		cut, m := n-2, []string(nil)
		if cut >= 0 {
			m = agoRe.FindStringSubmatch(words[cut]) // "5m ago"
		}
		if (m == nil || m[2] == "") && n >= 3 {
			cut, m = n-3, agoRe.FindStringSubmatch(words[n-3]+words[n-2]) // "5 min ago"
		}
		if m == nil || m[2] == "" {
			return nil, now, fmt.Errorf("timer: can't read %q as a time: %w", strings.Join(words, " "), ErrTimer)
		}
		v, _ := strconv.Atoi(m[1])
		unit := time.Minute
		if strings.HasPrefix(m[2], "h") {
			unit = time.Hour
		}
		return words[:cut], now.Add(-time.Duration(v) * unit), nil
	}
	if n > 0 {
		if m := clockRe.FindStringSubmatch(words[n-1]); m != nil {
			h, _ := strconv.Atoi(m[1])
			mi, _ := strconv.Atoi(m[2])
			y, mo, d := now.Date()
			at := time.Date(y, mo, d, h, mi, 0, 0, now.Location())
			if at.After(now) {
				return nil, now, fmt.Errorf("timer: %s is later than now", words[n-1])
			}
			cut := n - 1
			if cut > 0 && words[cut-1] == "at" {
				cut--
			}
			return words[:cut], at, nil
		}
	}
	return words, now, nil
}

// HelperArgs is the helper's argv for a start or stop, in timew's own
// form (verb, local time, tags) or a script's (verb, tags, --at time).
func (o TimerOp) HelperArgs(timew bool) []string {
	at := o.At.Format("2006-01-02T15:04:05")
	if timew {
		return append([]string{o.Verb, at}, o.Tags...)
	}
	return append(append([]string{o.Verb}, o.Tags...), "--at", at)
}

// RunTimer starts or stops the timer through the helper, or reads its
// status, and says what it did.
func RunTimer(ctx context.Context, op TimerOp) (string, error) {
	p, _ := prefs.Load()
	var env []string
	if data := p.Integration("timew").Value("data"); data != "" {
		env = []string{"TIMEWARRIORDB=" + data}
	}
	if op.Verb == "status" {
		return timerStatus(ctx, &Client{data: p.Integration("timew").Value("data")}, op.At)
	}
	t, note, err := timerTool()
	if err != nil {
		return "", err
	}
	out, err := t.Run(ctx, companion.Opts{Timeout: 10 * time.Second, Env: env}, op.HelperArgs(filepath.Base(t.Path) == "timew" && len(t.Args) == 0)...)
	if err != nil {
		return strings.TrimSpace(string(out)), err
	}
	msg := fmt.Sprintf("timer %s at %s", map[string]string{"start": "started", "stop": "stopped"}[op.Verb], op.At.Format("15:04"))
	if len(op.Tags) > 0 {
		msg += ": " + strings.Join(op.Tags, " ")
	}
	msg += note
	if s := strings.TrimSpace(string(out)); s != "" {
		msg += "\n" + s
	}
	return msg, nil
}

// timerTool is the configured helper, or timew on PATH when the helper,
// or the script file it names, is missing; note then says so. A helper
// turned off stays off.
func timerTool() (companion.Tool, string, error) {
	t, err := companion.Find(HelperSpec)
	missing := errors.Is(err, companion.ErrMissing)
	for _, a := range t.Args {
		if _, serr := os.Stat(a); err == nil && filepath.IsAbs(a) && serr != nil {
			missing, err = true, fmt.Errorf("timer helper script %s: %w", a, serr)
		}
	}
	if !missing {
		return t, "", err
	}
	p, lerr := companion.LookPath("timew")
	if lerr != nil {
		return t, "", err
	}
	return companion.Tool{Spec: HelperSpec, Path: p, Source: "PATH"}, fmt.Sprintf(" (helper missing, used timew: %v)", err), nil
}

// timerStatus is the open interval, if any, and today's total.
func timerStatus(ctx context.Context, c *Client, now time.Time) (string, error) {
	t, err := companion.Find(Spec)
	if err != nil {
		return "", err
	}
	c.tool = t
	ivs, err := c.Export(ctx, Midnight(now), now)
	if err != nil {
		return "", err
	}
	return StatusLine(ivs, now), nil
}

// StatusLine says what is running and how much was tracked today.
func StatusLine(ivs []Interval, now time.Time) string {
	from := Midnight(now)
	var total time.Duration
	running := "no timer running"
	for _, iv := range ivs {
		e := iv.End
		if e.IsZero() {
			e = now
			running = fmt.Sprintf("running: %s since %s (%s)", strings.Join(iv.Tags, " "), iv.Start.Local().Format("15:04"), hm(now.Sub(iv.Start)))
		}
		s := iv.Start
		if s.Before(from) {
			s = from
		}
		if e.After(s) {
			total += e.Sub(s)
		}
	}
	return fmt.Sprintf("%s; today %s", running, hm(total))
}

// hm is d to the minute: 1h5m, 30m, 0m.
func hm(d time.Duration) string {
	s := strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
	if s == "" {
		return "0m"
	}
	return s
}

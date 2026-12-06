// Package timew is fleet's timewarrior adapter. It reads with `timew
// export <range>` to show the time spent on a thread today, and with
// [ext.threads] timew = true the task CLI task's start and stop drive
// timewarrior through the user's own on-modify hook. Fleet writes only for
// `fleet timer` start and stop (ADR-301), through a helper (timer.go).
// Timewarrior is an optional install: without it the time is unknown and
// fleet doctor says how to get it. TIMEWARRIORDB comes from
// [integrations.timew] data.
package timew

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// Spec is timewarrior as a companion: $FLEET_TIMEW, then
// [integrations.timew] path, then timew on PATH. The fixtures are from 1.9.
var Spec = companion.Register(companion.Spec{
	Name:    "timew",
	Env:     []string{"FLEET_TIMEW"},
	Version: []string{"--version"},
	Min:     "1.4",
	Feature: "time spent on fleet threads today",
	Hint:    "install timewarrior (https://timewarrior.net) with the system package manager",
})

const timeout = 5 * time.Second

// Interval is one tracked interval; End is zero while it is open.
type Interval struct {
	Start time.Time
	End   time.Time
	Tags  []string
}

// Client runs timew against one database.
type Client struct {
	tool companion.Tool
	data string // TIMEWARRIORDB; "" = timewarrior's own default
}

// Open finds timew. The error is a *companion.Error when it is missing,
// off or too old.
func Open() (*Client, error) {
	t, err := companion.Find(Spec)
	if err != nil {
		return nil, err
	}
	p, _ := prefs.Load()
	return &Client{tool: t, data: p.Integration("timew").Value("data")}, nil
}

const stamp = "20060102T150405Z"

// Export runs `timew export <from> - <to>`.
func (c *Client) Export(ctx context.Context, from, to time.Time) ([]Interval, error) {
	o := companion.Opts{Timeout: timeout}
	if c.data != "" {
		o.Env = []string{"TIMEWARRIORDB=" + c.data}
	}
	const arg = "2006-01-02T15:04:05"
	out, err := c.tool.Run(ctx, o, "export", from.Local().Format(arg), "-", to.Local().Format(arg))
	if err != nil {
		return nil, err
	}
	return Parse(out)
}

// Parse reads `timew export` output.
func Parse(out []byte) ([]Interval, error) {
	var raw []struct {
		Start string   `json:"start"`
		End   string   `json:"end"`
		Tags  []string `json:"tags"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("timew export: unreadable output: %w", err)
	}
	ivs := make([]Interval, 0, len(raw))
	for _, r := range raw {
		s, err := time.Parse(stamp, r.Start)
		if err != nil {
			continue
		}
		iv := Interval{Start: s, Tags: r.Tags}
		if r.End != "" {
			iv.End, _ = time.Parse(stamp, r.End)
		}
		ivs = append(ivs, iv)
	}
	return ivs, nil
}

// Spent is the time the intervals that carry any of tags overlap
// [from, now]; an open interval runs until now.
func Spent(ivs []Interval, from, now time.Time, tags ...string) time.Duration {
	want := map[string]bool{}
	for _, t := range tags {
		if t != "" {
			want[t] = true
		}
	}
	var d time.Duration
	for _, iv := range ivs {
		hit := false
		for _, t := range iv.Tags {
			hit = hit || want[t]
		}
		if !hit {
			continue
		}
		s, e := iv.Start, iv.End
		if e.IsZero() || e.After(now) {
			e = now
		}
		if s.Before(from) {
			s = from
		}
		if e.After(s) {
			d += e.Sub(s)
		}
	}
	return d
}

// Midnight is the start of t's local day.
func Midnight(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

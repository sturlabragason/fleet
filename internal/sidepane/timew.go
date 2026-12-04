package sidepane

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/timew"
)

// The time tracker view (ADR-261, pro): today and this week by tag from
// timew export, the running interval, one open over longOpen flagged.
func init() {
	Register(View{Name: "timew", Title: "Timewarrior", Line: "today and this week by tag, the running timer",
		Defaults: Config{Every: 30 * time.Second}, Render: renderTimew})
}

// longOpen is when a running interval is probably a forgotten timer.
const longOpen = 10 * time.Hour

// tagTotal is the time one tag got in a window.
type tagTotal struct {
	Tag string
	D   time.Duration
}

// sumTags totals the intervals clipped to [from, to) per tag (an interval
// counts for each of its tags) and overall, longest tag first.
func sumTags(ivs []timew.Interval, from, to, now time.Time) ([]tagTotal, time.Duration) {
	by := map[string]time.Duration{}
	var total time.Duration
	for _, iv := range ivs {
		end := iv.End
		if end.IsZero() {
			end = now
		}
		s, e := maxTime(iv.Start, from), minTime(end, to)
		if !e.After(s) {
			continue
		}
		d := e.Sub(s)
		total += d
		tags := iv.Tags
		if len(tags) == 0 {
			tags = []string{"(untagged)"}
		}
		for _, t := range tags {
			by[t] += d
		}
	}
	out := make([]tagTotal, 0, len(by))
	for t, d := range by {
		out = append(out, tagTotal{t, d})
	}
	slices.SortFunc(out, func(a, b tagTotal) int {
		if c := cmp.Compare(b.D, a.D); c != 0 {
			return c
		}
		return cmp.Compare(a.Tag, b.Tag)
	})
	return out, total
}

// weekStart is Monday 00:00 of now's week, in now's zone.
func weekStart(now time.Time) time.Time {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	back := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -back)
}

func renderTimew(ctx context.Context, r Req) (string, error) {
	c, err := timew.Open()
	if err != nil {
		return "", err
	}
	ws := weekStart(r.Now)
	ivs, err := c.Export(ctx, ws, ws.AddDate(0, 0, 7))
	if err != nil {
		return "", err
	}
	return timewBody(ivs, r.Now, r.Width), nil
}

// timewBody is the timew view for intervals already read.
func timewBody(ivs []timew.Interval, now time.Time, width int) string {
	var b strings.Builder
	for _, iv := range ivs {
		if !iv.End.IsZero() {
			continue
		}
		open := now.Sub(iv.Start)
		fmt.Fprintf(&b, "%s %s  %s since %s\n", st.ok.Render("▶ running"), strings.Join(iv.Tags, " "),
			dur(open), iv.Start.In(now.Location()).Format("15:04"))
		if open > longOpen {
			b.WriteString(st.err.Render(fmt.Sprintf("⚠ open %s: forgotten? timew stop, or timew modify end", dur(open))) + "\n")
		}
	}
	if b.Len() == 0 {
		b.WriteString(st.dim.Render("no timer running") + "\n")
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	section(&b, "Today", ivs, day, day.AddDate(0, 0, 1), now, width)
	ws := weekStart(now)
	section(&b, "This week", ivs, ws, ws.AddDate(0, 0, 7), now, width)
	return b.String()
}

func section(b *strings.Builder, head string, ivs []timew.Interval, from, to, now time.Time, width int) {
	tags, total := sumTags(ivs, from, to, now)
	fmt.Fprintf(b, "\n%s  %s\n", st.head.Render(head), dur(total))
	for _, t := range tags {
		fmt.Fprintf(b, "  %-*s %8s\n", max(width-12, 8), clip(t.Tag, max(width-12, 8)), dur(t.D))
	}
}

// dur is a duration as 3h05m or 12m.
func dur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

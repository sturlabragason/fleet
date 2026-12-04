package threads

import (
	"fmt"
	"strings"
	"time"
)

// card renders Card: neutral words, a few short lines.
func card(t Thread, now time.Time) string {
	var b strings.Builder
	b.WriteString(oneLine(t.Title, 80))
	if t.Area != "" && t.Area != "other" {
		b.WriteString(" · " + t.Area)
	}
	b.WriteString("\n")
	if t.Stopped != "" {
		b.WriteString("stopped: " + oneLine(t.Stopped, 100) + "\n")
	}
	if t.Next != "" {
		b.WriteString("next: " + oneLine(t.Next, 100) + "\n")
	}
	var meta []string
	switch t.State {
	case Paused, Parked:
		meta = append(meta, string(t.State))
	case Done:
		meta = append(meta, "done")
	case LetGo:
		meta = append(meta, "let go")
		if t.Reason != "" {
			meta[0] += ": " + oneLine(t.Reason, 60)
		}
	}
	switch {
	case t.Live != "" && !t.Parked:
		meta = append(meta, t.Live+" is on it")
	case t.Touched.IsZero():
	case t.State == Quiet:
		meta = append(meta, "quiet "+ago(now.Sub(t.Touched)))
	default:
		meta = append(meta, "last touched "+ago(now.Sub(t.Touched))+" ago")
	}
	if t.Today > 0 {
		meta = append(meta, spent(t.Today)+" today")
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, " · ") + "\n")
	}
	if t.Resume != "" {
		b.WriteString("resume: " + t.Resume + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// TaskLine is one pending task on a thread: kind, text, whose queue.
func TaskLine(k Task) string {
	s := oneLine(k.Text, 100)
	if k.Kind != "" {
		s = k.Kind + ": " + s
	}
	if k.Queue != "" && k.For == "" {
		s += " (queue " + k.Queue + ")"
	}
	return s
}

// ago is a rough idle time: "5 min", "2 h", "3 d".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "1 min"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d d", int(d/(24*time.Hour)))
}

// spent is time on a thread: "25 min", "1 h 20 min".
func spent(d time.Duration) string {
	d = d.Round(time.Minute)
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}

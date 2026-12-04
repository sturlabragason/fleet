package sidepane

import (
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pomodoro"
)

// pomodoroBlock is the running pomodoro (ADR-286) at the top of the panels
// view: phase, time left, a bar of the phase gone by and the round, then
// the controls; "" when no timer runs. It only reads: the watcher moves
// the saved state on, this draws where it is now.
func pomodoroBlock(home string, now time.Time, width int) string {
	s := pomodoro.Load(home)
	if !s.Running() {
		return ""
	}
	c, err := pomodoro.LoadConfig()
	if err != nil {
		logx.For("sidepane").Warn("pomodoro config", "err", err) // the defaults still apply
	}
	s, _ = pomodoro.Advance(c, s, now)
	return pomodoroBody(c, s, now, width)
}

func pomodoroBody(c pomodoro.Config, s pomodoro.State, now time.Time, width int) string {
	if !s.Running() {
		return ""
	}
	style, ctl := st.warn, "skip · stop"
	if s.Phase == pomodoro.Focus {
		style = st.ok
	}
	if !s.Paused.IsZero() {
		style, ctl = st.dim, "paused · resume · skip · stop"
	} else {
		ctl = "pause · " + ctl
	}
	left, total := s.Left(c, now), c.Len(s.Phase)
	w := min(max(width-30, 5), 20)
	n := w
	if total > 0 {
		n = int(int64(w) * int64(total-left) / int64(total))
	}
	head := fmt.Sprintf("● %s %s ", s.Phase, pomodoro.Clock(left))
	return style.Bold(true).Render(head) + style.Render(strings.Repeat("▓", n)) + st.dim.Render(strings.Repeat("░", w-n)) +
		style.Render(fmt.Sprintf(" %d/%d", s.Round, c.Rounds)) + "\n" +
		st.dim.Render("  fleet pomodoro "+ctl) + "\n\n"
}

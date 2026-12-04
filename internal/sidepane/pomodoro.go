package sidepane

import (
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pomodoro"
)

// PomodoroTarget prefixes a pomodoro button's target: "pomodoro:<op>" runs
// `fleet pomodoro <op>` in the pane (ADR-286), "pomodoro:toggle" starts,
// pauses or resumes.
const PomodoroTarget = "pomodoro:"

// pomodoroKeys are the panels view's shortcuts for the timer; j, k and
// Enter stay with the rows.
var pomodoroKeys = map[byte]string{'p': PomodoroTarget + "toggle", 's': PomodoroTarget + "skip", 'x': PomodoroTarget + "stop"}

func pomodoroButton(label, op string) Button {
	return Button{Label: label, Target: PomodoroTarget + op}
}

// pomodoroBlock is the pomodoro (ADR-286) at the top of the panels view:
// phase, time left, a bar of the phase gone by and the round, then its
// buttons; a start button when no timer runs. It only reads: the watcher
// moves the saved state on, this draws where it is now.
func pomodoroBlock(home string, now time.Time, width int) []Row {
	s := pomodoro.Load(home)
	c, err := pomodoro.LoadConfig()
	if err != nil {
		logx.For("sidepane").Warn("pomodoro config", "err", err) // the defaults still apply
	}
	s, _ = pomodoro.Advance(c, s, now)
	return pomodoroRows(c, s, now, width)
}

func pomodoroRows(c pomodoro.Config, s pomodoro.State, now time.Time, width int) []Row {
	if !s.Running() {
		return []Row{{Text: st.dim.Render("◌ pomodoro · p"), Buttons: []Button{pomodoroButton("▶ start", "start")}}, {}}
	}
	style, toggle := st.warn, pomodoroButton("‖ pause", "pause")
	if s.Phase == pomodoro.Focus {
		style = st.ok
	}
	if !s.Paused.IsZero() {
		style, toggle = st.dim, pomodoroButton("▶ resume", "resume")
	}
	left, total := s.Left(c, now), c.Len(s.Phase)
	w := min(max(width-30, 5), 20)
	n := w
	if total > 0 {
		n = int(int64(w) * int64(total-left) / int64(total))
	}
	head := fmt.Sprintf("● %s %s ", s.Phase, pomodoro.Clock(left))
	if !s.Paused.IsZero() {
		head = fmt.Sprintf("‖ %s %s paused ", s.Phase, pomodoro.Clock(left))
	}
	status := style.Bold(true).Render(head) + style.Render(strings.Repeat("▓", n)) + st.dim.Render(strings.Repeat("░", w-n)) +
		style.Render(fmt.Sprintf(" %d/%d", s.Round, c.Rounds))
	return []Row{
		{Text: status},
		{Text: " ", Buttons: []Button{toggle, pomodoroButton("» skip", "skip"), pomodoroButton("■ stop", "stop")}},
		{Text: st.dim.Render("  keys: p pause/resume · s skip · x stop")},
		{},
	}
}

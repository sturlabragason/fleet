package sidepane

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pomodoro"
)

// PomodoroTarget prefixes a pomodoro button's target: "pomodoro:<op>" runs
// `fleet pomodoro <op>` in the pane (ADR-286), "pomodoro:toggle" starts,
// pauses or resumes, "pomodoro:ready" starts a due phase and does nothing
// else.
const PomodoroTarget = "pomodoro:"

// PomodoroView is the pomodoro's own side pane tile (ADR-336): the phase, a
// countdown and its keys in a few rows; `fleet pomodoro start` opens it.
const PomodoroView = "pomodoro"

// pomodoroHeight is the tile's rows: title, status, buttons, keys and the
// hint line an activation shows.
const pomodoroHeight = 5

var pomodoroView = View{Name: PomodoroView, Title: "pomodoro", Line: "the pomodoro timer: phase, countdown and its keys",
	Defaults: Config{Every: time.Second}, Keys: pomodoroKeys, Height: pomodoroHeight,
	Rows: func(_ context.Context, r Req) ([]Row, error) { return pomodoroBlock(r.Home, r.Now, r.Width), nil }}

// pomodoroKeys are the tile's shortcuts; Enter starts a due phase.
var pomodoroKeys = map[byte]string{'p': PomodoroTarget + "toggle", 's': PomodoroTarget + "skip", 'x': PomodoroTarget + "stop", '\r': PomodoroTarget + "ready"}

func pomodoroButton(label, op string) Button {
	return Button{Label: label, Target: PomodoroTarget + op}
}

// pomodoroBlock is the pomodoro (ADR-286) in its tile: phase, time left, a bar of the phase gone by and the round, then its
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
		return []Row{{Text: st.dim.Render("◌ stopped"), Buttons: []Button{pomodoroButton("▶ start", "start")}},
			{Text: st.dim.Render("keys: p start · q close")}}
	}
	if s.Waiting() {
		return dueRows(c, s, now)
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
		{Text: st.dim.Render("keys: p pause/resume · s skip · x stop · q close")},
	}
}

// dueRows are a phase that ended and the next one waiting for the user: a
// line that flashes every other second until they start it.
func dueRows(c pomodoro.Config, s pomodoro.State, now time.Time) []Row {
	style := st.warn.Bold(true)
	if s.Phase == pomodoro.Focus {
		style = st.ok.Bold(true)
	}
	if now.Unix()%2 == 0 {
		style = style.Reverse(true)
	}
	head := fmt.Sprintf("◉ %s %s ready · round %d/%d", s.Phase, pomodoro.Clock(c.Len(s.Phase)), s.Round, c.Rounds)
	if c.AutoStart > 0 {
		head += " · starts in " + pomodoro.Clock(max(s.Due.Add(c.AutoStart).Sub(now), 0))
	}
	return []Row{
		{Text: style.Render(head), Target: PomodoroTarget + "start"},
		{Text: " ", Buttons: []Button{pomodoroButton("▶ start "+string(s.Phase), "start"), pomodoroButton("» skip", "skip"), pomodoroButton("■ stop", "stop")}},
		{Text: st.dim.Render("keys: Enter or p start · s skip · x stop · q close")},
	}
}

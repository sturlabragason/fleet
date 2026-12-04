package sidepane

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/pomodoro"
)

func TestPomodoroRows(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	c := pomodoro.Config{Focus: 20 * time.Minute, ShortBreak: 5 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 4}
	tests := []struct {
		name    string
		s       pomodoro.State
		want    []string
		buttons []string
	}{
		{"stopped offers start", pomodoro.State{}, []string{"◌ pomodoro"}, []string{"pomodoro:start"}},
		{"focus half gone", pomodoro.State{Phase: pomodoro.Focus, Round: 2, Start: t0.Add(-10 * time.Minute)},
			[]string{"● focus 10:00 ▓▓▓▓▓▓▓▓▓▓░░░░░░░░░░ 2/4", "p pause/resume · s skip · x stop"},
			[]string{"pomodoro:pause", "pomodoro:skip", "pomodoro:stop"}},
		{"paused break", pomodoro.State{Phase: pomodoro.ShortBreak, Round: 1, Start: t0.Add(-time.Minute), Paused: t0},
			[]string{"‖ break 04:00 paused"}, []string{"pomodoro:resume", "pomodoro:skip", "pomodoro:stop"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var text, buttons []string
			for _, r := range pomodoroRows(c, tt.s, t0, 60) {
				text = append(text, ansi.Strip(r.Text))
				for _, b := range r.Buttons {
					buttons = append(buttons, b.Target)
				}
			}
			got := strings.Join(text, "\n")
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("got %q, want it to contain %q", got, w)
				}
			}
			if !slices.Equal(buttons, tt.buttons) {
				t.Errorf("buttons %v, want %v", buttons, tt.buttons)
			}
		})
	}
}

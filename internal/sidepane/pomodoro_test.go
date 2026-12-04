package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/pomodoro"
)

func TestPomodoroBody(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	c := pomodoro.Config{Focus: 20 * time.Minute, ShortBreak: 5 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 4}
	tests := []struct {
		name string
		s    pomodoro.State
		want []string
	}{
		{"stopped draws nothing", pomodoro.State{}, nil},
		{"focus half gone", pomodoro.State{Phase: pomodoro.Focus, Round: 2, Start: t0.Add(-10 * time.Minute)},
			[]string{"● focus 10:00 ▓▓▓▓▓▓▓▓▓▓░░░░░░░░░░ 2/4", "fleet pomodoro pause · skip · stop"}},
		{"paused break", pomodoro.State{Phase: pomodoro.ShortBreak, Round: 1, Start: t0.Add(-time.Minute), Paused: t0},
			[]string{"● break 04:00", "paused · resume"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ansi.Strip(pomodoroBody(c, tt.s, t0, 60))
			if tt.want == nil && got != "" {
				t.Fatalf("got %q, want nothing", got)
			}
			for _, w := range tt.want {
				if !strings.Contains(got, w) {
					t.Errorf("got %q, want it to contain %q", got, w)
				}
			}
		})
	}
}

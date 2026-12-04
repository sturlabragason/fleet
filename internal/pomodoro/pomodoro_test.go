package pomodoro

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var (
	t0  = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	cfg = Config{Focus: 20 * time.Minute, ShortBreak: 5 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 2}
)

func at(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

func TestAdvance(t *testing.T) {
	tests := []struct {
		name    string
		s       State
		now     time.Time
		want    State
		changed bool
	}{
		{"mid focus", State{Focus, 1, t0, time.Time{}}, at(19), State{Focus, 1, t0, time.Time{}}, false},
		{"focus ends in a short break", State{Focus, 1, t0, time.Time{}}, at(20), State{ShortBreak, 1, at(20), time.Time{}}, true},
		{"short break ends in the next round", State{ShortBreak, 1, at(20), time.Time{}}, at(26), State{Focus, 2, at(25), time.Time{}}, true},
		{"last round's focus ends in the long break", State{Focus, 2, at(25), time.Time{}}, at(45), State{LongBreak, 2, at(45), time.Time{}}, true},
		{"long break ends the set", State{LongBreak, 2, at(45), time.Time{}}, at(60), State{}, true},
		{"a restart passes several phases", State{Focus, 1, t0, time.Time{}}, at(46), State{LongBreak, 2, at(45), time.Time{}}, true},
		{"a paused timer stays", State{Focus, 1, t0, at(5)}, at(90), State{Focus, 1, t0, at(5)}, false},
		{"stopped stays stopped", State{}, at(90), State{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := Advance(cfg, tt.s, tt.now)
			if !got.same(tt.want) || changed != tt.changed {
				t.Errorf("Advance = %+v, %v; want %+v, %v", got, changed, tt.want, tt.changed)
			}
		})
	}
}

func TestDo(t *testing.T) {
	running := State{Focus, 1, t0, time.Time{}}
	paused := State{Focus, 1, t0, at(5)}
	tests := []struct {
		name    string
		s       State
		op      string
		now     time.Time
		want    State
		wantErr bool
	}{
		{"start begins focus 1", State{}, "start", at(0), running, false},
		{"start on a running timer changes nothing", running, "start", at(3), running, false},
		{"start resumes a pause", paused, "start", at(10), State{Focus, 1, at(5), time.Time{}}, false},
		{"pause", running, "pause", at(5), paused, false},
		{"pause twice", paused, "pause", at(6), paused, true},
		{"resume shifts the start by the pause", paused, "resume", at(10), State{Focus, 1, at(5), time.Time{}}, false},
		{"resume a running timer", running, "resume", at(5), running, true},
		{"skip focus to its break", running, "skip", at(5), State{ShortBreak, 1, at(5), time.Time{}}, false},
		{"skip a paused phase", paused, "skip", at(7), State{ShortBreak, 1, at(7), time.Time{}}, false},
		{"skip with nothing running", State{}, "skip", at(5), State{}, true},
		{"stop", paused, "stop", at(5), State{}, false},
		{"unknown op", running, "lap", at(5), running, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := Do(cfg, tt.s, tt.op, tt.now)
			if (err != nil) != tt.wantErr || !got.same(tt.want) {
				t.Errorf("Do(%s) = %+v, %v; want %+v, err %v", tt.op, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestLeftAndDescribe(t *testing.T) {
	paused := State{Focus, 2, t0, at(5)}
	if got := paused.Left(cfg, at(60)); got != 15*time.Minute {
		t.Errorf("paused Left = %v, want 15m", got)
	}
	if got, want := Describe(cfg, paused, at(60)), "focus 15:00 left · round 2/2 · paused"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
	if got := Clock(1500 * time.Millisecond); got != "00:02" {
		t.Errorf("Clock rounds up: %q", got)
	}
}

func TestLoadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[pomodoro]\nfocus = 25m\nshort_break = \"3m\"\nrounds = 3\nlong_break = nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", p)
	c, err := LoadConfig()
	want := Config{Focus: 25 * time.Minute, ShortBreak: 3 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 3}
	if err != nil || c != want {
		t.Errorf("LoadConfig = %+v, %v; want %+v", c, err, want)
	}
}

func TestUpdatePersists(t *testing.T) {
	home := t.TempDir()
	if err := Update(home, func(s State) (State, error) {
		s, _, err := Do(cfg, s, "start", t0)
		return s, err
	}); err != nil {
		t.Fatal(err)
	}
	if got := Load(home); !got.same(State{Focus, 1, t0, time.Time{}}) {
		t.Errorf("Load after start = %+v", got)
	}
}

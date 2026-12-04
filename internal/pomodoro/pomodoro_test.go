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

// due is phase p of round r, waiting since minute m.
func due(p Phase, r, m int) State { return State{Phase: p, Round: r, Due: at(m)} }

func TestAdvance(t *testing.T) {
	auto := cfg
	auto.AutoStart = time.Minute
	tests := []struct {
		name    string
		c       Config
		s       State
		now     time.Time
		want    State
		changed bool
	}{
		{"mid focus", cfg, State{Focus, 1, t0, time.Time{}, time.Time{}}, at(19), State{Focus, 1, t0, time.Time{}, time.Time{}}, false},
		{"focus ends in a due short break", cfg, State{Focus, 1, t0, time.Time{}, time.Time{}}, at(20), due(ShortBreak, 1, 20), true},
		{"a due break waits for the user", cfg, due(ShortBreak, 1, 20), at(90), due(ShortBreak, 1, 20), false},
		{"short break ends in the next round, due", cfg, State{ShortBreak, 1, at(20), time.Time{}, time.Time{}}, at(26), due(Focus, 2, 25), true},
		{"last round's focus ends in a due long break", cfg, State{Focus, 2, at(25), time.Time{}, time.Time{}}, at(45), due(LongBreak, 2, 45), true},
		{"long break ends the set", cfg, State{LongBreak, 2, at(45), time.Time{}, time.Time{}}, at(60), State{}, true},
		{"a restart stops at the first due phase", cfg, State{Focus, 1, t0, time.Time{}, time.Time{}}, at(46), due(ShortBreak, 1, 20), true},
		{"auto_start waits its delay", auto, due(ShortBreak, 1, 20), at(20), due(ShortBreak, 1, 20), false},
		{"auto_start starts the break after it", auto, due(ShortBreak, 1, 20), at(21), State{ShortBreak, 1, at(21), time.Time{}, time.Time{}}, false},
		{"auto_start passes several phases", auto, State{Focus, 1, t0, time.Time{}, time.Time{}}, at(47), due(LongBreak, 2, 47), true},
		{"a paused timer stays", cfg, State{Focus, 1, t0, at(5), time.Time{}}, at(90), State{Focus, 1, t0, at(5), time.Time{}}, false},
		{"stopped stays stopped", cfg, State{}, at(90), State{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := Advance(tt.c, tt.s, tt.now)
			if !got.same(tt.want) || changed != tt.changed {
				t.Errorf("Advance = %+v, %v; want %+v, %v", got, changed, tt.want, tt.changed)
			}
		})
	}
}

func TestDo(t *testing.T) {
	running := State{Focus, 1, t0, time.Time{}, time.Time{}}
	paused := State{Focus, 1, t0, at(5), time.Time{}}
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
		{"start resumes a pause", paused, "start", at(10), State{Focus, 1, at(5), time.Time{}, time.Time{}}, false},
		{"pause", running, "pause", at(5), paused, false},
		{"pause twice", paused, "pause", at(6), paused, true},
		{"resume shifts the start by the pause", paused, "resume", at(10), State{Focus, 1, at(5), time.Time{}, time.Time{}}, false},
		{"resume a running timer", running, "resume", at(5), running, true},
		{"skip focus to its break", running, "skip", at(5), State{ShortBreak, 1, at(5), time.Time{}, time.Time{}}, false},
		{"skip a paused phase", paused, "skip", at(7), State{ShortBreak, 1, at(7), time.Time{}, time.Time{}}, false},
		{"skip with nothing running", State{}, "skip", at(5), State{}, true},
		{"stop", paused, "stop", at(5), State{}, false},
		{"start begins a due break", due(ShortBreak, 1, 20), "start", at(30), State{ShortBreak, 1, at(30), time.Time{}, time.Time{}}, false},
		{"resume begins a due break", due(ShortBreak, 1, 20), "resume", at(30), State{ShortBreak, 1, at(30), time.Time{}, time.Time{}}, false},
		{"a due break has nothing to pause", due(ShortBreak, 1, 20), "pause", at(30), due(ShortBreak, 1, 20), true},
		{"skip a due break starts the next focus", due(ShortBreak, 1, 20), "skip", at(30), State{Focus, 2, at(30), time.Time{}, time.Time{}}, false},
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
	paused := State{Focus, 2, t0, at(5), time.Time{}}
	if got := paused.Left(cfg, at(60)); got != 15*time.Minute {
		t.Errorf("paused Left = %v, want 15m", got)
	}
	if got, want := Describe(cfg, paused, at(60)), "focus 15:00 left · round 2/2 · paused"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
	if got, want := Describe(cfg, due(ShortBreak, 1, 20), at(60)), "break 05:00 ready · round 1/2 · fleet pomodoro start begins it"; got != want {
		t.Errorf("Describe due = %q, want %q", got, want)
	}
	if got := Clock(1500 * time.Millisecond); got != "00:02" {
		t.Errorf("Clock rounds up: %q", got)
	}
}

func TestLoadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[pomodoro]\nfocus = 25m\nshort_break = \"3m\"\nrounds = 3\nlong_break = nope\nauto_start = 10s\nsound = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", p)
	c, err := LoadConfig()
	want := Config{Focus: 25 * time.Minute, ShortBreak: 3 * time.Minute, LongBreak: 15 * time.Minute, Rounds: 3, AutoStart: 10 * time.Second}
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
	if got := Load(home); !got.same(State{Focus, 1, t0, time.Time{}, time.Time{}}) {
		t.Errorf("Load after start = %+v", got)
	}
}

func TestAnnounceDue(t *testing.T) {
	auto := cfg
	auto.AutoStart = 30 * time.Second
	tests := []struct {
		c    Config
		s    State
		want string
	}{
		{cfg, due(ShortBreak, 1, 20), "pomodoro: short break, 05:00 · ready: press p or Enter in the panels pane, or fleet pomodoro start"},
		{auto, due(ShortBreak, 1, 20), "pomodoro: short break, 05:00 · starts in 30s"},
		{cfg, State{Focus, 2, at(25), time.Time{}, time.Time{}}, "pomodoro: focus, round 2/2, 20:00"},
	}
	for _, tt := range tests {
		if got := Announce(tt.c, tt.s); got != tt.want {
			t.Errorf("Announce = %q, want %q", got, tt.want)
		}
	}
}

func TestBell(t *testing.T) {
	b := Bell()
	if string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || len(b) != 44+bellRate*bellSecs*2 {
		t.Fatalf("Bell is not a mono 16-bit WAV of %ds: % x… len %d", bellSecs, b[:16], len(b))
	}
	home := t.TempDir()
	p, err := BellFile(home)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(p); err != nil || len(got) != len(b) {
		t.Errorf("BellFile wrote %d bytes, %v", len(got), err)
	}
}

func TestResolve(t *testing.T) {
	running := State{Focus, 1, t0, time.Time{}, time.Time{}}
	paused := State{Focus, 1, t0, at(5), time.Time{}}
	waiting := due(ShortBreak, 1, 20)
	tests := []struct {
		op   string
		s    State
		want string
	}{
		{"toggle", State{}, "start"},
		{"toggle", waiting, "start"},
		{"toggle", running, "pause"},
		{"toggle", paused, "resume"},
		{"ready", waiting, "start"},
		{"ready", running, "status"},
		{"skip", waiting, "skip"},
	}
	for _, tt := range tests {
		if got := Resolve(tt.op, tt.s); got != tt.want {
			t.Errorf("Resolve(%s, %+v) = %s, want %s", tt.op, tt.s, got, tt.want)
		}
	}
}

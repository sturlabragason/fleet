package timew

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

func TestParseTimer(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, time.Local)
	tests := []struct {
		words string
		verb  string
		tags  []string
		at    time.Time
		err   string
	}{
		{"", "status", nil, now, ""},
		{"status", "status", nil, now, ""},
		{"start acme", "start", []string{"acme"}, now, ""},
		{"start acme abc-12 5 min ago", "start", []string{"acme", "abc-12"}, now.Add(-5 * time.Minute), ""},
		{"start acme 5m ago", "start", []string{"acme"}, now.Add(-5 * time.Minute), ""},
		{"start acme 2 hours ago", "start", []string{"acme"}, now.Add(-2 * time.Hour), ""},
		{"start acme at 14:05", "start", []string{"acme"}, time.Date(2026, 12, 6, 14, 5, 0, 0, time.Local), ""},
		{"start 5 min ago", "", nil, now, "needs a tag"},
		{"start acme 20:00", "", nil, now, "later than now"},
		{"start acme ago", "", nil, now, "can't read"},
		{"start --help", "", nil, now, "may not start with"},
		{"start :yesterday", "", nil, now, "may not start with"},
		{"stop", "stop", nil, now, ""},
		{"stop 10 min ago", "stop", nil, now.Add(-10 * time.Minute), ""},
		{"stop acme", "", nil, now, "only a time"},
		{"status now", "", nil, now, "timer:"},
		{"delete", "", nil, now, "timer:"},
	}
	for _, tt := range tests {
		t.Run(tt.words, func(t *testing.T) {
			op, err := ParseTimer(strings.Fields(tt.words), now)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || op.Verb != tt.verb || !slices.Equal(op.Tags, tt.tags) || !op.At.Equal(tt.at) {
				t.Errorf("got %+v %v", op, err)
			}
		})
	}
}

func TestRunTimerHelperArgs(t *testing.T) {
	t.Setenv("FLEET_CONFIG", t.TempDir()+"/none.toml")
	var got []string
	orig := companion.Runner
	companion.Runner = func(_ context.Context, path string, args []string, _ companion.Opts) ([]byte, error) {
		got = append([]string{path}, args...)
		return []byte("Tracking acme\n"), nil
	}
	origLook := companion.LookPath
	companion.LookPath = func(p string) (string, error) {
		if strings.Contains(p, " ") {
			return "", errors.New("not found")
		}
		return p, nil
	}
	t.Cleanup(func() { companion.Runner, companion.LookPath = orig, origLook })
	at := time.Date(2026, 12, 6, 18, 55, 0, 0, time.Local)
	script := filepath.Join(t.TempDir(), "helper.py")
	if err := os.WriteFile(script, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start := TimerOp{Verb: "start", Tags: []string{"acme", "ABC-12"}, At: at}
	for _, c := range []struct {
		helper string
		op     TimerOp
		want   []string
	}{
		{"/usr/bin/timew", start, []string{"/usr/bin/timew", "start", "2026-12-06T18:55:00", "acme", "ABC-12"}},
		{"/bin/sh " + script, start, []string{"/bin/sh", script, "start", "acme", "ABC-12", "--at", "2026-12-06T18:55:00"}},
		{"/bin/sh " + script, TimerOp{Verb: "stop", At: at}, []string{"/bin/sh", script, "stop", "--at", "2026-12-06T18:55:00"}},
		// a helper whose script is gone falls back to timew's own form
		{"/bin/sh /gone/helper.py", start, []string{"timew", "start", "2026-12-06T18:55:00", "acme", "ABC-12"}},
	} {
		t.Setenv("FLEET_TIMER", c.helper)
		msg, err := RunTimer(t.Context(), c.op)
		if err != nil || !strings.HasSuffix(msg, "\nTracking acme") {
			t.Fatalf("%s: %q %v", c.helper, msg, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("argv = %v, want %v", got, c.want)
		}
	}
	companion.Runner = func(context.Context, string, []string, companion.Opts) ([]byte, error) {
		return []byte("There is no active time tracking."), errors.New("exit 255")
	}
	if _, err := RunTimer(t.Context(), TimerOp{Verb: "stop", At: at}); err == nil {
		t.Error("a failed helper is not an error")
	}
}

func TestStatusLine(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	ivs := []Interval{
		{Start: now.Add(-14 * time.Hour), End: now.Add(-11 * time.Hour), Tags: []string{"late"}},
		{Start: now.Add(-30 * time.Minute), Tags: []string{"acme", "abc-12"}},
	}
	if got := StatusLine(ivs, now); got != "running: acme abc-12 since 11:30 (30m); today 1h30m" {
		t.Errorf("got %q", got)
	}
	if got := StatusLine(nil, now); got != "no timer running; today 0m" {
		t.Errorf("got %q", got)
	}
}

// The reported forms reach a script helper as `start <tag>... --at <time>`
// and `stop --at <time>`.
func TestTimerWordsToScriptArgs(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 44, 0, 0, time.Local)
	for _, c := range []struct{ words, want string }{
		{"start acme 20 min ago", "start acme --at 2026-12-11T14:24:00"},
		{"start acme 14:23", "start acme --at 2026-12-11T14:23:00"},
		{"start acme 4.4 ABC-12 at 14:23", "start acme 4.4 ABC-12 --at 2026-12-11T14:23:00"},
		{"stop 5m ago", "stop --at 2026-12-11T14:39:00"},
		{"stop 14:40", "stop --at 2026-12-11T14:40:00"},
	} {
		op, err := ParseTimer(strings.Fields(c.words), now)
		if got := strings.Join(op.HelperArgs(false), " "); err != nil || got != c.want {
			t.Errorf("%q: %q %v, want %q", c.words, got, err, c.want)
		}
	}
}

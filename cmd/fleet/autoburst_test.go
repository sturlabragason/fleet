package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestBurstTick(t *testing.T) {
	gap := 30 * time.Minute
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	for _, tc := range []struct {
		name      string
		st        burstState
		last, now time.Time
		want      burstState
		act       burstAct
	}{
		{"first activity starts at it", burstState{}, at(0), at(1), burstState{Start: at(0), Auto: true, Seen: at(0)}, burstStarted},
		{"old activity starts nothing", burstState{}, at(0), at(40), burstState{}, burstNone},
		{"no activity ever", burstState{}, time.Time{}, at(1), burstState{}, burstNone},
		{"activity after a quiet gap", burstState{Seen: at(0)}, at(45), at(46), burstState{Start: at(45), Auto: true, Seen: at(45)}, burstStarted},
		{"activity right after a stop only moves seen", burstState{Seen: at(0)}, at(10), at(11), burstState{Seen: at(10)}, burstSeen},
		{"nothing new", burstState{Seen: at(10)}, at(10), at(15), burstState{Seen: at(10)}, burstNone},
		{"auto burst still active", burstState{Start: at(0), Auto: true}, at(20), at(45), burstState{Start: at(0), Auto: true}, burstNone},
		{"auto burst ends at the last activity", burstState{Start: at(0), Auto: true}, at(20), at(50), burstState{Seen: at(20)}, burstEnded},
		{"auto burst with no activity since start ends at start", burstState{Start: at(5), Auto: true}, at(0), at(40), burstState{Seen: at(5)}, burstEnded},
		{"hand burst is left alone", burstState{Start: at(0)}, at(0), at(300), burstState{Start: at(0)}, burstNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, act := burstTick(tc.st, tc.last, tc.now, gap)
			if got != tc.want || act != tc.act {
				t.Errorf("burstTick = %+v, %v; want %+v, %v", got, act, tc.want, tc.act)
			}
		})
	}
}

func TestUserActivity(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	write := func(t *testing.T, home, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unix := func(m int) string { return strconv.FormatInt(t0.Add(time.Duration(m)*time.Minute).Unix(), 10) }
	for _, tc := range []struct {
		name    string
		clients string
		setup   func(t *testing.T, home string)
		want    time.Time
	}{
		{"nothing", "", nil, time.Time{}},
		{"newest client key press", unix(3) + "\n" + unix(7) + "\n", nil, t0.Add(7 * time.Minute)},
		{"pane focus is newer", unix(3) + "\n", func(t *testing.T, home string) {
			t.Helper()
			write(t, home, "lastlook.json", `{"a1":"`+t0.Add(9*time.Minute).Format(time.RFC3339)+`"}`)
		}, t0.Add(9 * time.Minute)},
		{"deck answer is newer", unix(3), func(t *testing.T, home string) {
			t.Helper()
			write(t, home, "deck.json", `{"answered":{"c1":"`+t0.Add(12*time.Minute).Format(time.RFC3339)+`"}}`)
		}, t0.Add(12 * time.Minute)},
		{"capture is newer", unix(3), func(t *testing.T, home string) {
			t.Helper()
			write(t, home, "capture.log", "x\n")
			if err := os.Chtimes(capturePath(home), t0, t0.Add(15*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}, t0.Add(15 * time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.setup != nil {
				tc.setup(t, home)
			}
			if got := userActivity(home, tc.clients); !got.Equal(tc.want) {
				t.Errorf("userActivity = %v, want %v", got, tc.want)
			}
		})
	}
}

package keyring

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestParseLocked(t *testing.T) {
	for _, tc := range []struct {
		out     string
		ok, err bool
	}{
		{"b false\n", true, false},
		{"b true\n", false, false},
		{"", false, true},
	} {
		ok, err := parseLocked(tc.out)
		if ok != tc.ok || (err != nil) != tc.err {
			t.Errorf("parseLocked(%q) = %v, %v; want %v, err %v", tc.out, ok, err, tc.ok, tc.err)
		}
	}
}

// A locked keyring holds the start, shows the unlock line once after the
// timeout, and the tool starts as soon as it unlocks.
func TestWaitHintsOnceThenStartsOnUnlock(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unlockAt   time.Duration
		wantHint   bool
		wantResume bool
	}{
		{"already unlocked", 0, false, false},
		{"unlocks before timeout", 5 * time.Second, false, false},
		{"unlocks after timeout", 90 * time.Second, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				check := func(context.Context) (bool, error) {
					calls++
					if time.Since(start) >= tc.unlockAt {
						return true, nil
					}
					return false, errors.New("locked")
				}
				var out bytes.Buffer
				if err := Wait(t.Context(), check, 2*time.Second, Timeout, &out); err != nil {
					t.Fatal(err)
				}
				if got := strings.Count(out.String(), Hint); got != map[bool]int{true: 1}[tc.wantHint] {
					t.Errorf("hint shown %d times; out:\n%s", got, out.String())
				}
				if got := strings.Contains(out.String(), "unlocked, starting"); got != tc.wantResume {
					t.Errorf("resume line = %v; out:\n%s", got, out.String())
				}
				if tc.unlockAt > Timeout && calls < 2 {
					t.Errorf("checked %d times; it must keep retrying after the hint", calls)
				}
			})
		})
	}
}

func TestWaitStopsWithContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		never := func(context.Context) (bool, error) { return false, nil }
		if err := Wait(ctx, never, time.Second, Timeout, &bytes.Buffer{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Wait = %v; want deadline exceeded", err)
		}
	})
}

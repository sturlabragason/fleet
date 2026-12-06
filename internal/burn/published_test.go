package burn

import (
	"strings"
	"testing"
	"time"
)

func TestReviewDue(t *testing.T) {
	day := time.Date(2026, 12, 6, 0, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		name     string
		last, at time.Time
		want     bool
	}{
		{"never published, morning", time.Time{}, day.Add(7 * time.Hour), true},
		{"before the review hour", time.Time{}, day.Add(5 * time.Hour), false},
		{"already today", day.Add(6 * time.Hour), day.Add(23 * time.Hour), false},
		{"yesterday", day.Add(-12 * time.Hour), day.Add(6 * time.Hour), true},
	} {
		if got := (Published{ReviewAt: tc.last}).ReviewDue(tc.at); got != tc.want {
			t.Errorf("%s: due = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPublishedRoundTripAndBriefLines(t *testing.T) {
	home := t.TempDir()
	if _, ok := ReadPublished(home); ok {
		t.Fatal("state read from an empty home")
	}
	at := time.Date(2026, 12, 6, 6, 30, 0, 0, time.Local)
	p := Published{Through: at, Period: "6 Dec 01:00-03:00", URL: "https://x/burn-report/", Tally: Tally{Ran: 3, Merged: 1, Failed: 2},
		ReviewAt: at, ReviewURL: "https://x/burn-review/", ReviewBranches: 2}
	if err := WritePublished(home, p); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadPublished(home)
	if !ok || got.Tally != p.Tally || got.ReviewURL != p.ReviewURL || !got.Through.Equal(at) {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
	l := got.BriefLines()
	for _, want := range []string{"3 ran, 1 landed, 2 failed to start", "https://x/burn-report/", "2 burn branch(es) wait for review: https://x/burn-review/"} {
		if !strings.Contains(l, want) {
			t.Errorf("brief lines miss %q:\n%s", want, l)
		}
	}
}

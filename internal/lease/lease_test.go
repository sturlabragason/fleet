package lease

import (
	"errors"
	"testing"
	"time"
)

func TestTakeRenewReleaseAndExpiry(t *testing.T) {
	s := NewStore(t.TempDir())
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	if err := s.Take("r", "/a", "A", []string{"x.go"}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		worktree string
		at       time.Time
		want     error
	}{
		{"other worktree, live", "/b", now.Add(59 * time.Minute), ErrHeld},
		{"same worktree renews", "/a", now.Add(30 * time.Minute), nil},
		{"other worktree, past the first ttl but inside the renewed one", "/b", now.Add(75 * time.Minute), ErrHeld},
		{"other worktree after the renewed ttl", "/b", now.Add(91 * time.Minute), nil},
	} {
		if err := s.Take("r", tc.worktree, tc.worktree, []string{"x.go"}, time.Hour, tc.at); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err %v, want %v", tc.name, err, tc.want)
		}
	}
	if err := s.Take("other-repo", "/a", "A", []string{"x.go"}, time.Hour, now); err != nil {
		t.Fatalf("same path in another repo: %v", err)
	}
	n, err := s.Release("r", "/b", nil, now.Add(91*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("release: n %d err %v, want 1", n, err)
	}
	if ls, _ := s.List("r", now.Add(91*time.Minute)); len(ls) != 0 {
		t.Fatalf("leases left after release: %v", ls)
	}
}

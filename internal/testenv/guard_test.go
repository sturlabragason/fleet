package testenv

import "testing"

func TestGuarded(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"/h/git/repo", true},
		{"/h", true},
		{"/h/tmp/x", false}, // the temp dir may sit inside home
		{"/other/repo", false},
		{"/hx/repo", false},
	} {
		if got := guarded("/h", "/h/tmp", c.path); got != c.want {
			t.Errorf("guarded(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

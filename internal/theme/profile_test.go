package theme

import (
	"testing"

	"github.com/charmbracelet/colorprofile"
)

func TestProfile(t *testing.T) {
	cases := []struct {
		env  []string
		want colorprofile.Profile
	}{
		{[]string{"TERM=xterm-256color", "NO_COLOR=1"}, colorprofile.ASCII},
		{[]string{"TERM=dumb"}, colorprofile.NoTTY},
		{[]string{"TERM=tmux-256color", "TMUX=/tmp/s,1,0"}, colorprofile.TrueColor},
		{[]string{"TERM=tmux-256color", "TMUX=/tmp/s,1,0", "NO_COLOR=1"}, colorprofile.ASCII},
		{[]string{"TERM=xterm-256color"}, colorprofile.ANSI256},
	}
	for _, c := range cases {
		if got := Profile(c.env); got != c.want {
			t.Errorf("%v: %v, want %v", c.env, got, c.want)
		}
	}
}

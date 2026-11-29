package theme

import (
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/colorprofile"
)

// Profile is what a pane can show, from the environment: NO_COLOR keeps bold
// and italic but drops colour, TERM=dumb drops both. Inside tmux a 256-colour
// TERM still gets true colour: tmux maps it down itself when the outer
// terminal can't show it. Bubble Tea v2 alone would ask `tmux info`, which
// reports no RGB for tmux-256color, and draw 256 colours (ADR-225).
func Profile(env []string) colorprofile.Profile {
	p := colorprofile.Env(env)
	if p == colorprofile.ANSI256 {
		for _, kv := range env {
			if strings.HasPrefix(kv, "TMUX=") && len(kv) > len("TMUX=") {
				return colorprofile.TrueColor
			}
		}
	}
	return p
}

// Writer writes styled text to out with the colours out can show: none on a
// pipe, and true colour in tmux as in Profile.
func Writer(out io.Writer) *colorprofile.Writer {
	env := os.Environ()
	p := colorprofile.Detect(out, env)
	if p == colorprofile.ANSI256 {
		p = max(p, Profile(env))
	}
	return &colorprofile.Writer{Forward: out, Profile: p}
}

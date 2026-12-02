//go:build !windows

package sidepane

import (
	"os"
	"syscall"
)

// resize is the signal a terminal sends when the pane changes size.
var resize = []os.Signal{syscall.SIGWINCH}

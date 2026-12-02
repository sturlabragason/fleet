package sidepane

import "os"

// resize is empty on Windows, which has no SIGWINCH: the timer redraws.
var resize []os.Signal

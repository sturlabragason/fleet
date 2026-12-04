//go:build !windows

package peer

import (
	"errors"
	"syscall"
)

// wouldBlock reports a non-blocking lock that another holder has.
func wouldBlock(err error) bool { return errors.Is(err, syscall.EWOULDBLOCK) }

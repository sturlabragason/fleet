package peer

import (
	"errors"
	"syscall"
)

// errLockViolation is ERROR_LOCK_VIOLATION, LockFileEx's answer when
// LOCKFILE_FAIL_IMMEDIATELY finds the range locked.
const errLockViolation = syscall.Errno(33)

// wouldBlock reports a non-blocking lock that another holder has.
func wouldBlock(err error) bool { return errors.Is(err, errLockViolation) }

package proc

import "syscall"

// BootID is the kernel's id for this boot, new at every start of the
// machine (ADR-297); "" when it can't be read.
func BootID() string {
	id, err := syscall.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return id
}

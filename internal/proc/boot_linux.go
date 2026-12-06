package proc

import (
	"os"
	"path/filepath"
	"strings"
)

// BootID is the kernel's id for this boot, new at every start of the
// machine (ADR-297); "" when it can't be read.
func BootID() string {
	b, err := os.ReadFile(filepath.Join(root, "sys/kernel/random/boot_id"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

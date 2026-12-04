//go:build !windows

package peer

import (
	"os"
	"syscall"
)

// oNoFollow refuses to open a symlink as the last path element.
const oNoFollow = syscall.O_NOFOLLOW

// inode is fi's inode number, so a replaced file reads as changed.
func inode(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ino)
	}
	return 0
}

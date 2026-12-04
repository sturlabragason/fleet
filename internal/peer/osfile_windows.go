package peer

import "os"

// oNoFollow is 0: Windows has no O_NOFOLLOW, and creating a symlink there
// needs admin or developer mode.
const oNoFollow = 0

// inode is 0 on Windows; size and mtime still mark a change.
func inode(os.FileInfo) int64 { return 0 }

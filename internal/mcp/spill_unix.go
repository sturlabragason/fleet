//go:build unix

package mcp

import "syscall"

// openNonblock keeps opening a FIFO from blocking the server.
const openNonblock = syscall.O_NONBLOCK

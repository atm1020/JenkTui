//go:build unix

package main

import "syscall"

// A file replaced by a FIFO during open must not block the inspector.
const inspectReadFlags = syscall.O_NONBLOCK

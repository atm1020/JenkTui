//go:build unix

package main

import "syscall"

const replayReadFlags = syscall.O_NONBLOCK

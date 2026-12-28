//go:build !unix

package main

import "os"

const replayReadFlags = os.O_RDONLY

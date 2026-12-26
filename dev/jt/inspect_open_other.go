//go:build !unix

package main

import "os"

const inspectReadFlags = os.O_RDONLY

//go:build !unix

package main

import (
	"errors"
	"os"
)

func terminalSize(*os.File) (cols, rows int, ok bool) {
	return 0, 0, false
}

func defaultTmuxSocketDir() (string, error) {
	return "", errors.New("tmux socket discovery requires a Unix OS")
}

func currentUID() int {
	return -1
}

func socketOwnedBy(os.FileInfo, int) bool {
	return false
}

//go:build !unix

package main

import (
	"errors"
	"os"
	"os/exec"
)

func configureAttachCancel(*exec.Cmd) {}

func defaultTmuxSocketDir() (string, error) {
	return "", errors.New("tmux socket discovery requires a Unix OS")
}

func currentUID() int {
	return -1
}

func socketOwnedBy(os.FileInfo, int) bool {
	return false
}

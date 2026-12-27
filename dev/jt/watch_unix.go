//go:build unix

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func configureAttachCancel(cmd *exec.Cmd) {
	// Send SIGTERM so the read-only tmux attach client detaches and restores
	// the viewer's terminal instead of being SIGKILLed when switching sessions.
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 500 * time.Millisecond
}

func defaultTmuxSocketDir() (string, error) {
	base := strings.TrimSpace(os.Getenv("TMUX_TMPDIR"))
	if base == "" {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("tmux-%d", os.Getuid())), nil
}

func currentUID() int {
	return os.Getuid()
}

func socketOwnedBy(info os.FileInfo, uid int) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return st.Uid == uint32(uid)
}

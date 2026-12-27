//go:build unix

package main

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const reproCancelGrace = 12 * time.Second

func newProcessGroupCmd(ctx context.Context, name string, args ...string) (*exec.Cmd, func()) {
	return newProcessGroupCmdWithGrace(ctx, reproCancelGrace, name, args...)
}

func newProcessGroupCmdWithGrace(ctx context.Context, grace time.Duration, name string, args ...string) (*exec.Cmd, func()) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Leave headroom above grace so process-group SIGKILL fires before os/exec's
	// single-process WaitDelay kill.
	cmd.WaitDelay = grace + 2*time.Second

	done := make(chan struct{})
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() { close(done) })
	}

	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return nil
			}
			return cmd.Process.Kill()
		}
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-done:
				return
			case <-timer.C:
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
		}()
		return nil
	}
	return cmd, stop
}

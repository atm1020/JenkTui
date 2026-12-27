//go:build !unix

package main

import (
	"context"
	"os/exec"
	"time"
)

func newProcessGroupCmd(ctx context.Context, name string, args ...string) (*exec.Cmd, func()) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 12 * time.Second
	return cmd, func() {}
}

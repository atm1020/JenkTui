//go:build !unix

package main

import (
	"context"
	"os/exec"
)

func newProcessGroupCmd(ctx context.Context, name string, args ...string) (*exec.Cmd, func()) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = reproCancelGrace
	return cmd, func() {}
}

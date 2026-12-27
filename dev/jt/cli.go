package main

import (
	"context"
	"fmt"
	"io"

	"github.com/atm1020/jenktui/dev/driver"
)

// exitCodeError propagates a child process exit code without printing a jt prefix.
type exitCodeError struct {
	code int
}

func (e exitCodeError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// cmdCLI runs jenktui-cli in the RUN's isolated HOME and returns its exact
// stdout, stderr, and exit code.
func cmdCLI(ctx context.Context, s *driver.Session, args []string, stdout, stderr io.Writer) error {
	res, err := s.RunCLI(ctx, args)
	if err != nil {
		return err
	}
	_, _ = stdout.Write(res.Stdout)
	_, _ = stderr.Write(res.Stderr)
	if res.ExitCode != 0 {
		return exitCodeError{code: res.ExitCode}
	}
	return nil
}

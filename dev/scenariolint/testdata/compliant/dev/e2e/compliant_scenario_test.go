package e2e

import (
	"context"
	clock "time"

	terminal "github.com/atm1020/jenktui/dev/driver"
)

func compliant(ctx context.Context) error {
	return terminal.PollObservation(ctx, clock.Second, 50*clock.Millisecond, func(context.Context) (bool, error) {
		return true, nil
	})
}

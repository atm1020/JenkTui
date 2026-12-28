package e2e

import (
	shell "os/exec"
	clock "time"
)

// Fixture implementation is not a scenario, even when it is a Go test file.
func fixture() {
	_ = shell.Command("tmux", "capture-pane")
	clock.Sleep(clock.Second)
}

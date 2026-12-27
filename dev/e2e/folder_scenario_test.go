package main

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestReadyFolderCheckRejectsLoadingAndError(t *testing.T) {
	loadingFrame := strings.Join([]string{
		"╭─ items ─────────── 2 items ─╮",
		"│ NAME                        │",
		"│ Loading children...         │",
		"╰─────────────────────────────╯",
	}, "\n")
	if res := driver.Evaluate(driver.ParseFrame(loadingFrame), readyFolderCheck()); res.OK {
		t.Fatal("expected readyFolderCheck to reject still-loading folder frame")
	}

	errorFrame := strings.Join([]string{
		"╭─ items ─────────── 2 items ─╮",
		"│ NAME                        │",
		"│ Could not load children.    │",
		"╰─────────────────────────────╯",
	}, "\n")
	if res := driver.Evaluate(driver.ParseFrame(errorFrame), readyFolderCheck()); res.OK {
		t.Fatal("expected readyFolderCheck to reject failed folder frame")
	}

	readyFrame := strings.Join([]string{
		"╭─ items ─────────── 2 items ─╮",
		"│ NAME                        │",
		"│ \x1b[48;5;236m▸ Backend                  \x1b[0m │",
		"│   Frontend                  │",
		"╰─────────────────────────────╯",
	}, "\n")
	if res := driver.Evaluate(driver.ParseFrame(readyFrame), readyFolderCheck(
		driver.Present("Backend"),
		driver.Present("Frontend"),
		driver.Selected("Backend"),
	)); !res.OK {
		t.Fatalf("expected readyFolderCheck to pass on loaded folder frame: %+v", res.Failures)
	}
}

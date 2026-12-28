package main

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestCheckFavoriteNamesAligned(t *testing.T) {
	aligned := strings.Join([]string{
		"╭─ Favorites ────── 2 items ─╮",
		"│     Backend               │",
		"│   ⚙  mobile-app            │",
		"╰────────────────────────────╯",
	}, "\n")
	if err := checkFavoriteNamesAligned(driver.ParseFrame(aligned), "Backend", "mobile-app"); err != nil {
		t.Fatalf("expected aligned names to pass: %v", err)
	}

	misaligned := strings.Join([]string{
		"╭─ Favorites ────── 2 items ─╮",
		"│    Backend                │",
		"│   ⚙  mobile-app            │",
		"╰────────────────────────────╯",
	}, "\n")
	if err := checkFavoriteNamesAligned(driver.ParseFrame(misaligned), "Backend", "mobile-app"); err == nil {
		t.Fatal("expected misaligned names to fail")
	}
}

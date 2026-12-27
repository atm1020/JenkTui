package main

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestSearchScopeFolderRegexMatchesExpectedResult(t *testing.T) {
	if !searchScopeFolderLeafRe.MatchString("  ▸ Backend  Folder") {
		t.Fatal("expected folder leaf regex to match Backend result row")
	}
	if searchScopeFolderLeafRe.MatchString("  ▸ BackendExtra  Folder") {
		t.Fatal("expected folder leaf regex to reject BackendExtra")
	}
	if !searchScopeFolderParentRe.MatchString("  DevTeam  ") {
		t.Fatal("expected folder parent regex to match DevTeam")
	}
	if searchScopeFolderParentRe.MatchString("DevTeam » Frontend") {
		t.Fatal("expected folder parent regex to reject nested parent path")
	}
}

func TestSearchScopeScenarioMissingPaletteEntryFails(t *testing.T) {
	frame := strings.Join([]string{
		"╭─ Command Palette ────────╮",
		"│ > zzz                    │",
		"│   No matching commands   │",
		"╰──────────────────────────╯",
	}, "\n")
	if res := driver.Evaluate(driver.ParseFrame(frame), driver.CheckSpec{
		Region:  driver.DialogRegion(paletteDialogTitle),
		Clauses: []driver.Clause{driver.Selected("Search Jenkins")},
	}); res.OK {
		t.Fatal("expected missing Search Jenkins selection to fail")
	}
}

func TestSearchScopeEmptyResultsDialogCheck(t *testing.T) {
	frame := strings.Join([]string{
		"╭─ Global Search ──────────╮",
		"│ > zzz-no-such-item-atm58 │",
		"│ ──────────────────────── │",
		"│ No Jenkins results found │",
		"╰──────────────────────────╯",
	}, "\n")
	if res := driver.Evaluate(driver.ParseFrame(frame), driver.CheckSpec{
		Region: driver.DialogRegion(navSearchTitle),
		Clauses: []driver.Clause{
			driver.Present(searchScopeEmptyQuery),
			driver.Present("No Jenkins results found"),
			driver.NoSelection(),
		},
	}); !res.OK {
		t.Fatalf("expected empty Global Search dialog check to pass: %+v", res.Failures)
	}
}

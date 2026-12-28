package driver

import (
	"errors"
	"strings"
	"testing"
)

func sampleDialogANSI() string {
	// 24x6 framed dialog with a dynamic clock ("2m ago") on row 2 cols 16..22,
	// a dynamic build number ("#42") on row 3 cols 16..19, and a highlighted row
	// ("mobile-app") on row 3 cols 2..12.
	return strings.Join([]string{
		"╭─ Favorites ──────────╮",
		"│ Search Favorites...  │",
		"│ last run     2m ago  │",
		"│ \x1b[44;97;1mmobile-app\x1b[0m   #42     │",
		"│ enter navigate       │",
		"╰──────────────────────╯",
	}, "\n")
}

func sampleDynamicMasks() []SnapshotMask {
	return []SnapshotMask{
		{X: 15, Y: 2, W: 7, H: 1, Reason: "relative build age clock"},
		{X: 15, Y: 3, W: 3, H: 1, Reason: "dynamic build number"},
	}
}

func TestCompareFramesExactMatch(t *testing.T) {
	f := ParseFrame(sampleDialogANSI())
	res, err := CompareFrames(f, f, nil)
	if err != nil {
		t.Fatalf("CompareFrames: %v", err)
	}
	if !res.Match || res.TotalDiffs != 0 || res.SizeMismatch {
		t.Fatalf("expected match, got %+v", res)
	}
	if res.ExpectedW != 24 || res.ExpectedH != 6 {
		t.Fatalf("unexpected dimensions %dx%d", res.ExpectedW, res.ExpectedH)
	}
}

func TestCompareFramesStyleOnlySelectionChangeFails(t *testing.T) {
	exp := ParseFrame(sampleDialogANSI())
	// Same exact plain text, but remove selection highlight on "mobile-app".
	actRaw := strings.Replace(sampleDialogANSI(), "\x1b[44;97;1mmobile-app\x1b[0m", "mobile-app", 1)
	act := ParseFrame(actRaw)

	res, err := CompareFrames(exp, act, sampleDynamicMasks())
	if err != nil {
		t.Fatalf("CompareFrames: %v", err)
	}
	if res.Match {
		t.Fatalf("expected style-only selection change to fail despite dynamic masks")
	}
	if res.StyleDiffs != len("mobile-app") || res.TextDiffs != 0 {
		t.Fatalf("expected %d style diffs and 0 text diffs, got style=%d text=%d",
			len("mobile-app"), res.StyleDiffs, res.TextDiffs)
	}
	diff := FormatDiff(res)
	if !strings.Contains(diff, "SSSSSSSSSS") {
		t.Fatalf("expected style marker row in diff:\n%s", diff)
	}
}

func TestCompareFramesDynamicMasksAllowClockAndBuildNumber(t *testing.T) {
	exp := ParseFrame(sampleDialogANSI())
	actRaw := strings.Replace(sampleDialogANSI(), "2m ago", "9h ago", 1)
	actRaw = strings.Replace(actRaw, "#42", "#99", 1)
	act := ParseFrame(actRaw)

	// Without masks, dynamic fields fail.
	unmasked, err := CompareFrames(exp, act, nil)
	if err != nil {
		t.Fatalf("CompareFrames unmasked: %v", err)
	}
	if unmasked.Match {
		t.Fatalf("expected unmasked dynamic change to fail")
	}

	// With explicit documented masks, dynamic fields pass.
	masked, err := CompareFrames(exp, act, sampleDynamicMasks())
	if err != nil {
		t.Fatalf("CompareFrames masked: %v", err)
	}
	if !masked.Match {
		t.Fatalf("expected masked dynamic change to pass, got:\n%s", FormatDiff(masked))
	}
	if masked.MaskedCells != 10 {
		t.Fatalf("expected 10 masked cells, got %d", masked.MaskedCells)
	}
}

func TestCompareFramesMissingBorderFailsDespiteMasks(t *testing.T) {
	exp := ParseFrame(sampleDialogANSI())
	actRaw := strings.Replace(sampleDialogANSI(), "╭", " ", 1)
	act := ParseFrame(actRaw)

	res, err := CompareFrames(exp, act, sampleDynamicMasks())
	if err != nil {
		t.Fatalf("CompareFrames: %v", err)
	}
	if res.Match || res.BorderDiffs == 0 {
		t.Fatalf("expected missing border to fail despite masks, got %+v", res)
	}
	if !strings.Contains(FormatDiff(res), "B") {
		t.Fatalf("expected border marker B in diff:\n%s", FormatDiff(res))
	}
}

func TestCompareFramesMisplacedWideTextFailsDespiteMasks(t *testing.T) {
	exp := ParseFrame(strings.Join([]string{
		"╭─ Favorites ──────────╮",
		"│ Search Favorites...  │",
		"│ last run     2m ago  │",
		"│ 中文                 │",
		"│ enter navigate       │",
		"╰──────────────────────╯",
	}, "\n"))
	// Shift the wide CJK text one column to the right (same total visual width,
	// different cell alignment and continuation placement).
	act := ParseFrame(strings.Join([]string{
		"╭─ Favorites ──────────╮",
		"│ Search Favorites...  │",
		"│ last run     9m ago  │",
		"│  中文                │",
		"│ enter navigate       │",
		"╰──────────────────────╯",
	}, "\n"))

	res, err := CompareFrames(exp, act, sampleDynamicMasks())
	if err != nil {
		t.Fatalf("CompareFrames: %v", err)
	}
	if res.Match || res.WidthDiffs == 0 {
		t.Fatalf("expected misplaced wide text to fail with width/wide diffs despite masks, got %+v", res)
	}
	if !strings.Contains(FormatDiff(res), "W") {
		t.Fatalf("expected width marker W in diff:\n%s", FormatDiff(res))
	}
}

func TestCompareFramesClippingFailsDespiteMasks(t *testing.T) {
	exp := ParseFrame(sampleDialogANSI())
	// Clip the right 2 columns of every row.
	act := CropFrame(exp, Rect{X: 0, Y: 0, W: exp.Width() - 2, H: exp.Height()})

	res, err := CompareFrames(exp, act, sampleDynamicMasks())
	if err != nil {
		t.Fatalf("CompareFrames: %v", err)
	}
	if res.Match || !res.SizeMismatch {
		t.Fatalf("expected clipping/size mismatch to fail despite masks, got %+v", res)
	}
	if res.BorderDiffs == 0 {
		t.Fatalf("expected clipped right border to be flagged as border diff, got %+v", res)
	}
}

func TestValidateMasksRejectsInvalidMasks(t *testing.T) {
	cases := []struct {
		name  string
		masks []SnapshotMask
	}{
		{"empty reason", []SnapshotMask{{X: 1, Y: 1, W: 2, H: 1, Reason: "   "}}},
		{"zero width", []SnapshotMask{{X: 1, Y: 1, W: 0, H: 1, Reason: "clock"}}},
		{"negative x", []SnapshotMask{{X: -1, Y: 1, W: 2, H: 1, Reason: "clock"}}},
		{"out of bounds", []SnapshotMask{{X: 20, Y: 1, W: 10, H: 1, Reason: "clock"}}},
		{"full frame", []SnapshotMask{{X: 0, Y: 0, W: 24, H: 6, Reason: "everything"}}},
		{"union covers full frame", []SnapshotMask{
			{X: 0, Y: 0, W: 24, H: 3, Reason: "top half"},
			{X: 0, Y: 3, W: 24, H: 3, Reason: "bottom half"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMasks(tc.masks, 24, 6)
			if !errors.Is(err, ErrInvalidArg) {
				t.Fatalf("expected ErrInvalidArg for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestExtractRegionFrameAndRenderANSIRoundTrip(t *testing.T) {
	screen := strings.Join([]string{
		"header background line line line",
		"bg  ╭─ Favorites ──────╮  bg    ",
		"bg  │ \x1b[38;2;137;180;250m中文\x1b[0m item        │  bg    ",
		"bg  ╰──────────────────╯  bg    ",
		"footer background line line line",
	}, "\n")
	f := ParseFrame(screen)
	sub, reg, err := ExtractRegionFrame(f, DialogRegion("Favorites"))
	if err != nil {
		t.Fatalf("ExtractRegionFrame: %v", err)
	}
	if reg.Title != "Favorites" || sub.Width() != 20 || sub.Height() != 3 {
		t.Fatalf("unexpected region %+v size=%dx%d", reg, sub.Width(), sub.Height())
	}

	rendered := RenderANSI(sub)
	reparsed := ParseFrame(rendered)
	res, err := CompareFrames(sub, reparsed, nil)
	if err != nil {
		t.Fatalf("CompareFrames round-trip: %v", err)
	}
	if !res.Match {
		t.Fatalf("RenderANSI round-trip mismatch:\n%s", FormatDiff(res))
	}

	// Highlighted diff contains ANSI escapes and legend.
	modified := ParseFrame(strings.Replace(rendered, "item", "ITEM", 1))
	diffRes, err := CompareFrames(reparsed, modified, nil)
	if err != nil {
		t.Fatalf("CompareFrames diff: %v", err)
	}
	ansiDiff := FormatDiffANSI(diffRes)
	if !strings.Contains(ansiDiff, "\x1b[41;97m") || !strings.Contains(ansiDiff, "Legend:") {
		t.Fatalf("expected ANSI highlight and legend, got:\n%q", ansiDiff)
	}
}

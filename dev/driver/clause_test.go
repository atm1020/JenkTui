package driver

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestClausesRejectMisleadingBackgroundAndWrongHighlight(t *testing.T) {
	t.Parallel()

	// Background screen contains "mobile-app" (and even a highlighted row with
	// "mobile-app"!) behind the open Favorites dialog, while inside Favorites
	// "api-service" is the highlighted row and "mobile-app" is unselected.
	bgLines := []string{
		strings.Repeat(" ", 100),
		"  Health Score: 100%  mobile-app  (background text)",
		makeSelectedLine(100, " ▸ mobile-app   background-selected-row"),
		"  #557 mobile-app background line",
		"  #556 mobile-app background line",
		"  #555 mobile-app background line",
		"  #554 mobile-app background line",
		"  #553 mobile-app background line",
		"  #552 mobile-app background line",
		"  #551 mobile-app background line",
		"  #550 mobile-app background line",
		makeFooterLine(100, " admin · Local │ DevTeam » Frontend » mobile-app   ? help "),
	}
	dialog := makeBox("Favorites", "2 items", 56, testAccentFG, []string{
		"  > Search Favorites...",
		strings.Repeat("─", 54),
		makeSelectedLine(54, " ▸ ⚙  api-service                       Job"),
		makeSelectedSubLine(54, "      DevTeam » Backend"),
		strings.Repeat("─", 54),
		"   ⚙  mobile-app                        Job",
		"      DevTeam » Frontend",
	})
	f := ParseFrame(overlayAt(strings.Join(bgLines, "\n"), dialog, 22, 2))

	// 1. Correct selected row (and 2nd-line breadcrumb) passes inside Favorites.
	res := Evaluate(f, CheckSpec{
		Region: DialogRegion("Favorites"),
		Clauses: []Clause{
			Present("mobile-app"),
			Selected("api-service"),
			Selected("DevTeam » Backend"),
			Absent("Health Score"),
		},
	})
	if !res.OK {
		t.Fatalf("valid Favorites assertion failed: %+v", res.Failures)
	}

	// 2. Wrong highlighted row ("mobile-app" is unselected inside Favorites,
	//    even though it is highlighted on the underlying screen!) MUST fail.
	resWrong := Evaluate(f, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Selected("mobile-app")},
	})
	if resWrong.OK {
		t.Fatal("Selected(mobile-app) falsely passed when api-service is highlighted")
	}
	if len(resWrong.Failures) != 1 || !strings.Contains(strings.Join(resWrong.Failures[0].Observed, "\n"), "api-service") {
		t.Errorf("failure should report observed highlighted row api-service: %+v", resWrong.Failures)
	}

	// 3. Background-only text ("Health Score") MUST fail Present inside Favorites.
	resBG := Evaluate(f, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Present("Health Score")},
	})
	if resBG.OK {
		t.Fatal("Present(Health Score) falsely matched background screen outside dialog")
	}

	// 4. Stale dialog title ("Global Search") MUST fail even for negative clauses.
	resStale := Evaluate(f, CheckSpec{
		Region:  DialogRegion("Global Search"),
		Clauses: []Clause{Absent("Health Score"), NoSelection()},
	})
	if resStale.OK || !errors.Is(resStale.RegionErr, ErrRegionNotFound) {
		t.Fatalf("stale dialog check = %+v, want ErrRegionNotFound", resStale)
	}
}

func TestSelectionRejectsPlainPointerWithoutHighlightStyle(t *testing.T) {
	t.Parallel()

	// Misleading row contains literal "▸ mobile-app" but has NO highlight background
	// or reverse video (simulating stripped/broken selection styling).
	dialog := makeBox("Favorites", "1 item", 50, testAccentFG, []string{
		"  > Search Favorites...",
		strings.Repeat("─", 48),
		" ▸ ⚙  mobile-app                        Job",
		"      DevTeam » Frontend",
	})
	f := ParseFrame(dialog)

	res := Evaluate(f, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Selected("mobile-app")},
	})
	if res.OK {
		t.Fatal("Selected passed for plain unstyled ▸ text without highlight style")
	}

	// NoSelection succeeds when focus is in the search input (with a 1-cell cursor block).
	dialogWithInputCursor := makeBox("Favorites", "1 item", 50, testAccentFG, []string{
		"  > \x1b[7m \x1b[0mSearch Favorites...",
		strings.Repeat("─", 48),
		"   ⚙  mobile-app                        Job",
		"      DevTeam » Frontend",
	})
	fCursor := ParseFrame(dialogWithInputCursor)
	resNone := Evaluate(fCursor, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Present("mobile-app"), NoSelection()},
	})
	if !resNone.OK {
		t.Fatalf("NoSelection failed when only a 1-cell input cursor was reversed: %+v", resNone.Failures)
	}
}

func TestAlignmentClippingAndWideCharacterOffsets(t *testing.T) {
	t.Parallel()

	// Wide emoji "🚀" takes 2 display cells, while ASCII "a " also takes 2 cells,
	// so "deploy" and "build" both start at interior col 5.
	alignedDialog := makeBox("Favorites", "2 items", 52, testAccentFG, []string{
		"  🚀 deploy",
		"  a  build",
		"                  No more items                   ",
	})
	fAligned := ParseFrame(alignedDialog)

	res := Evaluate(fAligned, CheckSpec{
		Region: DialogRegion("Favorites"),
		Clauses: []Clause{
			AtColumn("deploy", 5),
			AtColumn("build", 5),
			ColumnsAligned("deploy", "build"),
			Aligned("🚀 deploy", AlignLeft, 2),
			Aligned("No more items", AlignCenter, 1),
			NotClipped("deploy"),
			NoClipping(),
		},
	})
	if !res.OK {
		t.Fatalf("expected aligned wide-char frame to pass, got %+v", res.Failures)
	}

	// Off-center text must fail AlignCenter.
	offCenter := ParseFrame(makeBox("Favorites", "", 52, testAccentFG, []string{
		"          No more items                           ",
	}))
	if r := Evaluate(offCenter, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{Aligned("No more items", AlignCenter, 1)}}); r.OK {
		t.Fatal("AlignCenter passed on off-center text")
	}

	// Split wide character across a rect boundary must fail NoClipping and NotClipped.
	fWide := ParseFrame("A🚀B")
	if r := Evaluate(fWide, CheckSpec{Region: RectRegion(Rect{X: 0, Y: 0, W: 2, H: 1}), Clauses: []Clause{NoClipping()}}); r.OK {
		t.Fatal("NoClipping passed when wide character was split at rect right edge")
	}
	if r := Evaluate(fWide, CheckSpec{Region: RectRegion(Rect{X: 0, Y: 0, W: 2, H: 1}), Clauses: []Clause{NotClipped("A")}}); r.OK {
		t.Fatal("NotClipped passed when row had a split wide character")
	}

	// Now shift "build" by 1 cell because wide-char offset was miscalculated.
	misalignedDialog := makeBox("Favorites", "2 items", 52, testAccentFG, []string{
		"  🚀 deploy",
		"  a build",
	})
	fMisaligned := ParseFrame(misalignedDialog)

	resMis := Evaluate(fMisaligned, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{ColumnsAligned("deploy", "build")},
	})
	if resMis.OK {
		t.Fatal("ColumnsAligned passed despite 1-cell wide-character offset mismatch")
	}

	// Right-aligned badge check and failure when misaligned.
	rightOK := ParseFrame(makeBox("Favorites", "", 40, testAccentFG, []string{
		"  mobile-app                     Job  ",
	}))
	if r := Evaluate(rightOK, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{Aligned("Job", AlignRight, 2)}}); !r.OK {
		t.Fatalf("AlignRight failed on valid row: %+v", r.Failures)
	}
	if r := Evaluate(rightOK, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{Aligned("mobile-app", AlignRight, 2)}}); r.OK {
		t.Fatal("AlignRight passed on left-aligned text")
	}

	// Clipped / truncated text with ellipsis must fail both NoClipping and NotClipped.
	clippedDialog := makeBox("Favorites", "", 30, testAccentFG, []string{
		"  mobile-app-very-long…     ",
		"  … (3 more lines)",
	})
	fClipped := ParseFrame(clippedDialog)
	if r := Evaluate(fClipped, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{NoClipping()}}); r.OK {
		t.Fatal("NoClipping passed on frame with truncation ellipses")
	}
	if r := Evaluate(fClipped, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{NotClipped("mobile-app-very-long")}}); r.OK {
		t.Fatal("NotClipped passed when text was immediately followed by ellipsis")
	}
	if r := Evaluate(fClipped, CheckSpec{Region: DialogRegion("Favorites"), Clauses: []Clause{NotClipped("mobile-app-very-long-name")}}); r.OK {
		t.Fatal("NotClipped passed when truncated full text was missing")
	}
}

func TestStyleChangesDetected(t *testing.T) {
	t.Parallel()

	errRed := RGBColor(243, 139, 168)
	mutedGrey := RGBColor(108, 112, 134)

	styledDialog := makeBox("Error", "", 44, testAccentFG, []string{
		"  \x1b[1;38;2;243;139;168mBuild failed\x1b[0m",
	})
	fOK := ParseFrame(styledDialog)

	if r := Evaluate(fOK, CheckSpec{
		Region: DialogRegion("Error"),
		Clauses: []Clause{
			HasStyle("Build failed", StyleMatcher{FG: &errRed, Emphasis: EmphasisBold}),
		},
	}); !r.OK {
		t.Fatalf("HasStyle failed on matching styled frame: %+v", r.Failures)
	}

	// Change color from red to grey and drop bold -> must fail.
	restyledDialog := makeBox("Error", "", 44, testAccentFG, []string{
		"  \x1b[38;2;108;112;134mBuild failed\x1b[0m",
	})
	fChanged := ParseFrame(restyledDialog)

	rChanged := Evaluate(fChanged, CheckSpec{
		Region: DialogRegion("Error"),
		Clauses: []Clause{
			HasStyle("Build failed", StyleMatcher{FG: &errRed, Emphasis: EmphasisBold}),
		},
	})
	if rChanged.OK {
		t.Fatal("HasStyle passed despite foreground color and emphasis change")
	}
	if !strings.Contains(strings.Join(rChanged.Failures[0].Observed, "\n"), mutedGrey.String()) {
		t.Errorf("failure should report observed grey color %s: %+v", mutedGrey, rChanged.Failures)
	}
}

func TestEvaluateRegionGoneAndMultiClauseSingleFrame(t *testing.T) {
	t.Parallel()

	homeScreen := "Jenkins   2.492.1\n\n" + makeFooterLine(60, " admin · Local │ home   ? help ")
	fHome := ParseFrame(homeScreen)

	// RegionGone passes when Favorites is not open.
	if r := Evaluate(fHome, CheckSpec{Region: DialogRegion("Favorites"), RegionGone: true}); !r.OK {
		t.Fatalf("RegionGone failed when dialog was absent: %+v", r.Failures)
	}

	// RegionGone fails when Favorites IS open.
	fav := makeBox("Favorites", "1 item", 36, testAccentFG, []string{
		makeSelectedLine(34, " ▸ ⚙  mobile-app"),
	})
	fOpen := ParseFrame(overlayAt(homeScreen, fav, 12, 0))
	if r := Evaluate(fOpen, CheckSpec{Region: DialogRegion("Favorites"), RegionGone: true}); r.OK {
		t.Fatal("RegionGone passed while Favorites dialog was still open")
	}

	// Multi-clause single-frame evaluation: if one clause fails, overall check fails
	// while still checking against the exact same frame.
	rMulti := Evaluate(fOpen, CheckSpec{
		Region: DialogRegion("Favorites"),
		Clauses: []Clause{
			PresentRegex(regexp.MustCompile(`mobile-app`)),
			SelectedRegex(regexp.MustCompile(`mobile-app`)),
			Absent("mobile-app"), // contradictory on the same frame
		},
	})
	if rMulti.OK || len(rMulti.Failures) != 1 {
		t.Fatalf("multi-clause evaluation = %+v, want 1 failure", rMulti)
	}
}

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

func TestRegionGoneStrictProof(t *testing.T) {
	t.Parallel()

	bg := strings.Repeat(strings.Repeat(" ", 100)+"\n", 18) + makeFooterLine(100, " admin · Local │ Favorites   ? help ")
	outerFav := makeBox("Favorites", "", 56, testAccentFG, []string{
		"  > Search Favorites...",
		strings.Repeat("─", 54),
		"   ⚙  mobile-app",
		"      DevTeam » Frontend",
		"",
		"",
	})
	nestedConfirm := makeBox("Confirm", "", 20, testAccentFG, []string{"  Delete? y/n"})
	goneFav := CheckSpec{Region: DialogRegion("Favorites"), RegionGone: true}

	t.Run("nested dialog fully inside target fails gone", func(t *testing.T) {
		t.Parallel()
		one := overlayAt(bg, outerFav, 22, 2)
		nested := overlayAt(one, nestedConfirm, 30, 4)
		res := Evaluate(ParseFrame(nested), goneFav)
		if res.OK {
			t.Fatal("RegionGone passed while Favorites was still open beneath nested Confirm dialog")
		}
		if len(res.Failures) == 0 || !strings.Contains(res.Failures[0].Reason+strings.Join(res.Failures[0].Observed, " "), "Favorites") {
			t.Errorf("failure should name Favorites and location: %+v", res.Failures)
		}
	})

	t.Run("nested dialog crossing target wall fails gone", func(t *testing.T) {
		t.Parallel()
		one := overlayAt(bg, outerFav, 22, 2)
		crossing := overlayAt(one, nestedConfirm, 70, 4)
		res := Evaluate(ParseFrame(crossing), goneFav)
		if res.OK {
			t.Fatal("RegionGone passed while Favorites wall was crossed by Confirm dialog")
		}
		if len(res.Failures) == 0 || !strings.Contains(strings.Join(res.Failures[0].Observed, " "), "row=2") {
			t.Errorf("failure should name what was seen and where: %+v", res.Failures)
		}
	})

	t.Run("broken border with target title fails gone", func(t *testing.T) {
		t.Parallel()
		lines := strings.Split(outerFav, "\n")
		// Drop bottom border to simulate a half-drawn / broken dialog frame.
		broken := overlayAt(bg, strings.Join(lines[:len(lines)-1], "\n"), 22, 2)
		res := Evaluate(ParseFrame(broken), goneFav)
		if res.OK {
			t.Fatal("RegionGone passed on broken/half-drawn Favorites border")
		}
		if len(res.Failures) == 0 || !strings.Contains(res.Failures[0].Reason, "malformed") {
			t.Errorf("expected malformed border reason, got %+v", res.Failures)
		}
	})

	t.Run("pane with wall covered by overlay fails pane gone", func(t *testing.T) {
		t.Parallel()
		leftPane := makeBox("[1] builds", "2 runs", 40, testDimFG, []string{
			" ▸ #557  mobile-app",
			"   #556  mobile-app",
			"", "", "", "", "", "", "", "",
		})
		rightPane := makeBox("[2] stages", "3 stages", 60, testDimFG, []string{
			"  Build",
			"  Test",
			"", "", "", "", "", "", "", "",
		})
		lLines, rLines := strings.Split(leftPane, "\n"), strings.Split(rightPane, "\n")
		pageLines := make([]string, 0, len(lLines)+2)
		pageLines = append(pageLines, strings.Repeat(" ", 100))
		for i := range lLines {
			pageLines = append(pageLines, lLines[i]+rLines[i])
		}
		pageLines = append(pageLines, makeFooterLine(100, " admin │ mobile-app "))
		withOverlay := overlayAt(strings.Join(pageLines, "\n"), outerFav, 22, 2)

		res := Evaluate(ParseFrame(withOverlay), CheckSpec{Region: PaneRegion("[1] builds"), RegionGone: true})
		if res.OK {
			t.Fatal("RegionGone passed for [1] builds while its right wall was covered by Favorites overlay")
		}
		if len(res.Failures) == 0 || !strings.Contains(strings.Join(res.Failures[0].Observed, " "), "[1] builds") {
			t.Errorf("failure should name [1] builds and location: %+v", res.Failures)
		}

		// Also cover [2] stages's top-left corner so only a partial right-anchored
		// top border remains; gone must still fail.
		overlayOnTop := overlayAt(strings.Join(pageLines, "\n"), outerFav, 22, 1)
		resRight := Evaluate(ParseFrame(overlayOnTop), CheckSpec{Region: PaneRegion("[1] builds"), RegionGone: true})
		if resRight.OK {
			t.Fatal("RegionGone passed for [1] builds while overlay covered its top-right corner")
		}
	})

	t.Run("title only in body text and footer passes gone", func(t *testing.T) {
		t.Parallel()
		palette := makeBox("Command Palette", "", 50, testAccentFG, []string{
			"  > Type to filter commands",
			strings.Repeat("─", 48),
			makeSelectedLine(48, "  Favorites                                   f"),
			"  My Runs                                     m",
		})
		bodyText := "  Press f to open Favorites\n\n" + bg
		withPalette := overlayAt(bodyText, palette, 25, 2)
		res := Evaluate(ParseFrame(withPalette), goneFav)
		if !res.OK {
			t.Fatalf("RegionGone failed when Favorites only appeared in body/palette/footer: %+v", res.Failures)
		}
	})

	t.Run("really closed passes gone", func(t *testing.T) {
		t.Parallel()
		home := "Jenkins   2.492.1\n\n  Shortcuts: f favorites\n" + makeFooterLine(80, " admin · Local │ home   ? help ")
		res := Evaluate(ParseFrame(home), goneFav)
		if !res.OK {
			t.Fatalf("RegionGone failed on closed home screen: %+v", res.Failures)
		}
	})
}

func TestNegativeClausesRejectPartlyCoveredRegion(t *testing.T) {
	t.Parallel()

	// My Runs pane with a selected row whose highlighted span and "hidden-job"
	// text (plus a hidden truncated label with ellipsis) sit inside columns 14..77,
	// plus an uncovered visible row at the bottom.
	myRunsCovered := makeBox("My Runs", "6 runs", 90, testDimFG, []string{
		"  job-a        #10  SUCCESS",
		"             a label cut off under the overlay here…                      ",
		"             " + makeSelectedLine(64, " ▸ hidden-job  #12  SUCCESS") + "           ",
		"  job-d        #13  SUCCESS",
		"  job-e        #14  SUCCESS",
		"  job-visible  #15  SUCCESS",
	}) + "\n" + makeFooterLine(90, " admin · Local │ My Runs   ? help ")

	fav := makeBox("Favorites", "1 item", 64, testAccentFG, []string{
		"   ⚙  other-fav                                        Job",
		"      DevTeam » Frontend",
	})
	// Overlay Favorites at x=13..76, y=1..4, completely hiding "hidden-job",
	// the truncated label ellipsis, and the highlighted row inside My Runs.
	coveredFrame := ParseFrame(overlayAt(myRunsCovered, fav, 13, 1))

	for name, clause := range map[string]Clause{
		"Absent":      Absent("hidden-job"),
		"AbsentRegex": AbsentRegex(regexp.MustCompile(`hidden-.*`)),
		"NoSelection": NoSelection(),
		"NoClipping":  NoClipping(),
	} {
		t.Run("covered_"+name, func(t *testing.T) {
			t.Parallel()
			res := Evaluate(coveredFrame, CheckSpec{
				Region:  PaneRegion("My Runs"),
				Clauses: []Clause{clause},
			})
			if res.OK {
				t.Fatalf("%s falsely passed on My Runs pane partly covered by Favorites", name)
			}
			if len(res.Failures) == 0 ||
				!strings.Contains(res.Failures[0].Reason, "partly covered") ||
				!strings.Contains(res.Failures[0].Reason, "Favorites") {
				t.Errorf("%s failure should say partly covered and name Favorites: %+v", name, res.Failures)
			}
		})
	}

	// Positive clauses on uncovered visible cells of My Runs still pass.
	if res := Evaluate(coveredFrame, CheckSpec{
		Region:  PaneRegion("My Runs"),
		Clauses: []Clause{Present("job-visible"), NotClipped("job-visible")},
	}); !res.OK {
		t.Fatalf("positive Present/NotClipped on visible row of covered pane failed: %+v", res.Failures)
	}

	// Same My Runs pane uncovered without hidden-job, selection, or ellipsis passes all negative clauses.
	myRunsUncovered := makeBox("My Runs", "2 runs", 90, testDimFG, []string{
		"  job-a        #10  SUCCESS",
		"  job-visible  #15  SUCCESS",
	}) + "\n" + makeFooterLine(90, " admin · Local │ My Runs   ? help ")
	uncoveredFrame := ParseFrame(myRunsUncovered)
	if res := Evaluate(uncoveredFrame, CheckSpec{
		Region: PaneRegion("My Runs"),
		Clauses: []Clause{
			Absent("hidden-job"),
			AbsentRegex(regexp.MustCompile(`hidden-.*`)),
			NoSelection(),
			NoClipping(),
		},
	}); !res.OK {
		t.Fatalf("uncovered My Runs pane failed negative clauses: %+v", res.Failures)
	}

	// Real My Runs live geometry: Favorites dialog starts at y=2 and crosses the
	// top border of the "runs" pane at y=4 (partially intersecting, not strictly inside).
	myRunsHeader := makeBox("my runs", "", 90, testDimFG, []string{"  My Runs"})
	runsPane := makeBox("runs", "4 runs", 90, testDimFG, []string{
		"  job-a        #10  SUCCESS",
		"  job-b        #11  SUCCESS",
		"  job-c        #12  SUCCESS",
		"  job-visible  #13  SUCCESS",
	})
	liveLikeScreen := strings.Repeat(" ", 90) + "\n" + myRunsHeader + "\n" + runsPane + "\n" + makeFooterLine(90, " admin · Local │ My Runs   ? help ")
	crossingFrame := ParseFrame(overlayAt(liveLikeScreen, fav, 13, 2))
	if res := Evaluate(crossingFrame, CheckSpec{
		Region:  PaneRegion("runs"),
		Clauses: []Clause{Absent("nonexistent-job")},
	}); res.OK {
		t.Fatal("Absent falsely passed on runs pane whose top edge was crossed by Favorites overlay")
	} else if len(res.Failures) == 0 || !strings.Contains(res.Failures[0].Reason, "partly covered") || !strings.Contains(res.Failures[0].Reason, "Favorites") {
		t.Errorf("crossing overlay failure should say partly covered by Favorites: %+v", res.Failures)
	}
	// Favorites itself remains an intact unoccluded dialog.
	if res := Evaluate(crossingFrame, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Present("other-fav"), Absent("job-visible")},
	}); !res.OK {
		t.Fatalf("Favorites dialog failed while crossing runs pane: %+v", res.Failures)
	}
}

func TestAllNegativeClausesRequireAppAnchor(t *testing.T) {
	t.Parallel()

	nonAppFrames := map[string]string{
		"loading":                "Loading...\n",
		"plain shell prompt":     "user@host:~/jenktui$ \n",
		"fg coloured shell":      "\x1b[32muser@host\x1b[0m:\x1b[34m~/jenktui\x1b[0m$ \n",
		"powerline shell prompt": "\x1b[44;37m user@host \x1b[42;30m ~/jenktui \x1b[0m$ " + strings.Repeat(" ", 40) + "\n",
		"full-bg coloured shell": "\x1b[44;37m user@host:~/jenktui$ " + strings.Repeat(" ", 58) + "\x1b[0m\n",
		"blank frame":            strings.Repeat(strings.Repeat(" ", 80)+"\n", 5),
	}

	for name, raw := range nonAppFrames {
		for regName, region := range map[string]RegionSpec{
			"screen": ScreenRegion(),
			"footer": FooterRegion(),
		} {
			t.Run(name+"_"+regName, func(t *testing.T) {
				t.Parallel()
				f := ParseFrame(raw)
				// Test Absent alone (so full-bg shell cannot accidentally fail via NoSelection)
				// as well as Absent + NoSelection together.
				for _, clauses := range [][]Clause{
					{Absent("Favorites")},
					{Absent("Favorites"), NoSelection()},
				} {
					res := Evaluate(f, CheckSpec{
						Region:  region,
						Clauses: clauses,
					})
					if res.OK {
						t.Fatalf("all-negative spec on %s (%s) falsely passed", name, regName)
					}
					if regName == "screen" && (len(res.Failures) == 0 || !strings.Contains(strings.ToLower(res.Failures[0].Reason), "not recognised")) {
						t.Errorf("screen failure on %s should say app was not recognised: %+v", name, res.Failures)
					}
				}
			})
		}
	}

	// RectRegion on a non-app frame must also fail closed for all-negative clauses.
	if res := Evaluate(ParseFrame("Loading...\n"), CheckSpec{
		Region:  RectRegion(Rect{X: 0, Y: 0, W: 10, H: 1}),
		Clauses: []Clause{Absent("Favorites")},
	}); res.OK {
		t.Fatal("all-negative spec on RectRegion of non-app frame falsely passed")
	}

	// Real JenkTui home frame with styled footer bar (matching live tmux capture-pane -e).
	realHome := strings.Join([]string{
		"",
		"                  Jenkins   2.492.1",
		"                  ctrl+p search  ·  f favorites  ·  m my runs",
		"",
		"\x1b[38;2;230;237;243m\x1b[48;2;27;44;65m \x1b[38;2;88;166;255m\uee35 \x1b[1m\x1b[38;2;230;237;243madmin\x1b[0m\x1b[38;2;125;133;144m\x1b[48;2;27;44;65m · \x1b[38;2;230;237;243mLocal \x1b[38;2;52;58;65m\x1b[48;2;22;26;32m│\x1b[38;2;230;237;243m \x1b[38;2;88;166;255mhome\x1b[39m" +
			strings.Repeat(" ", 40) +
			"\x1b[38;2;52;58;65m\x1b[48;2;22;26;32m│\x1b[48;2;27;44;65m \x1b[1m\x1b[38;2;88;166;255m?\x1b[0m\x1b[38;2;230;237;243m\x1b[48;2;27;44;65m help \x1b[0m",
	}, "\n")
	fHome := ParseFrame(realHome)

	for regName, region := range map[string]RegionSpec{
		"screen": ScreenRegion(),
		"footer": FooterRegion(),
	} {
		if res := Evaluate(fHome, CheckSpec{
			Region:  region,
			Clauses: []Clause{Absent("Favorites"), NoSelection()},
		}); !res.OK {
			t.Fatalf("real home frame (%s) failed all-negative spec: %+v", regName, res.Failures)
		}
	}
}

func TestCheckSpecRejectsContradictionsAndSelectedSubstringHint(t *testing.T) {
	t.Parallel()

	contradictions := []struct {
		name    string
		clauses []Clause
	}{
		{"same literal present and absent", []Clause{Present("mobile-app"), Absent("mobile-app")}},
		{"same regex present and absent", []Clause{PresentRegex(regexp.MustCompile(`^mobile`)), AbsentRegex(regexp.MustCompile(`^mobile`))}},
		{"selected with no-selection", []Clause{Selected("mobile-app"), NoSelection()}},
		{"selected regex with no-selection", []Clause{SelectedRegex(regexp.MustCompile(`mobile`)), NoSelection()}},
	}
	for _, tc := range contradictions {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := CheckSpec{Region: DialogRegion("Favorites"), Clauses: tc.clauses}
			if err := spec.Validate(); !errors.Is(err, ErrInvalidArg) {
				t.Fatalf("Validate() = %v, want ErrInvalidArg", err)
			}
		})
	}

	// Selected literal failure message must mention "substring" and "--selected-re".
	fav := ParseFrame(makeBox("Favorites", "1 item", 50, testAccentFG, []string{
		makeSelectedLine(48, " ▸ ⚙  api-service                       Job"),
	}))
	res := Evaluate(fav, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Selected("mobile-app")},
	})
	if res.OK || len(res.Failures) == 0 {
		t.Fatalf("expected Selected mismatch failure, got %+v", res)
	}
	reason := res.Failures[0].Reason
	if !strings.Contains(reason, "substring") || !strings.Contains(reason, "--selected-re") {
		t.Errorf("Selected failure reason = %q, want mention of substring and --selected-re", reason)
	}
}

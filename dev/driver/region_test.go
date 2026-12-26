package driver

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

const (
	testAccentFG = "\x1b[38;2;137;180;250m"
	testDimFG    = "\x1b[38;2;108;112;134m"
	testSelBG    = "\x1b[48;2;49;50;68m"
	testFooterBG = "\x1b[48;2;24;24;37m"
	testReset    = "\x1b[0m"
)

// makeBox builds a rounded framed box string with exact outer width and styled borders.
func makeBox(title, right string, width int, borderFG string, bodyLines []string) string {
	innerW := width - 2
	topPrefix := "╭─"
	if title != "" {
		topPrefix += " " + title + " "
	}
	topSuffix := "╮"
	if right != "" {
		topSuffix = " " + right + " ─╮"
	}
	midDashes := max(1, width-len([]rune(topPrefix))-len([]rune(topSuffix)))
	top := borderFG + topPrefix + strings.Repeat("─", midDashes) + topSuffix + testReset

	lines := make([]string, 0, len(bodyLines)+2)
	lines = append(lines, top)
	for _, line := range bodyLines {
		visW := ParseFrame(line).Width()
		pad := ""
		if visW < innerW {
			pad = strings.Repeat(" ", innerW-visW)
		}
		lines = append(lines, borderFG+"│"+testReset+line+pad+borderFG+"│"+testReset)
	}
	bot := borderFG + "╰" + strings.Repeat("─", innerW) + "╯" + testReset
	lines = append(lines, bot)
	return strings.Join(lines, "\n")
}

// overlayAt composites overlay lines onto base lines at (col, row) by cell columns.
func overlayAt(baseRaw, overlayRaw string, col, row int) string {
	base := ParseFrame(baseRaw)
	over := ParseFrame(overlayRaw)
	w := max(base.Width(), col+over.Width())
	h := max(base.Height(), row+over.Height())

	grid := make([][]Cell, h)
	for r := range h {
		grid[r] = make([]Cell, w)
		for c := range w {
			if cell, ok := base.Cell(r, c); ok {
				grid[r][c] = cell
			} else {
				grid[r][c] = Cell{Row: r, Col: c, Text: " ", Width: 1}
			}
		}
	}
	for r := range over.Height() {
		for c := range over.Width() {
			cell, _ := over.Cell(r, c)
			cell.Row = row + r
			cell.Col = col + c
			grid[row+r][col+c] = cell
		}
	}
	return renderCellsToANSI(grid)
}

func renderCellsToANSI(grid [][]Cell) string {
	var b strings.Builder
	for r, row := range grid {
		if r > 0 {
			b.WriteByte('\n')
		}
		var cur Style
		for _, cell := range row {
			if cell.Continuation {
				continue
			}
			if cell.Style != cur {
				b.WriteString(styleToSGR(cell.Style))
				cur = cell.Style
			}
			b.WriteString(cell.Text)
		}
		if !cur.IsDefault() {
			b.WriteString(testReset)
		}
	}
	return b.String()
}

func styleToSGR(s Style) string {
	if s.IsDefault() {
		return testReset
	}
	parts := []string{"0"}
	if s.Emphasis.Has(EmphasisBold) {
		parts = append(parts, "1")
	}
	if s.Emphasis.Has(EmphasisFaint) {
		parts = append(parts, "2")
	}
	if s.Emphasis.Has(EmphasisItalic) {
		parts = append(parts, "3")
	}
	if s.Emphasis.Has(EmphasisUnderline) {
		parts = append(parts, "4")
	}
	if s.Emphasis.Has(EmphasisReverse) {
		parts = append(parts, "7")
	}
	switch s.FG.Kind {
	case ColorBasic:
		if s.FG.Index < 8 {
			parts = append(parts, fmt.Sprintf("%d", 30+s.FG.Index))
		} else {
			parts = append(parts, fmt.Sprintf("%d", 90+s.FG.Index-8))
		}
	case ColorIndexed:
		parts = append(parts, fmt.Sprintf("38;5;%d", s.FG.Index))
	case ColorRGB:
		parts = append(parts, fmt.Sprintf("38;2;%d;%d;%d", s.FG.R, s.FG.G, s.FG.B))
	}
	switch s.BG.Kind {
	case ColorBasic:
		if s.BG.Index < 8 {
			parts = append(parts, fmt.Sprintf("%d", 40+s.BG.Index))
		} else {
			parts = append(parts, fmt.Sprintf("%d", 100+s.BG.Index-8))
		}
	case ColorIndexed:
		parts = append(parts, fmt.Sprintf("48;5;%d", s.BG.Index))
	case ColorRGB:
		parts = append(parts, fmt.Sprintf("48;2;%d;%d;%d", s.BG.R, s.BG.G, s.BG.B))
	}
	return "\x1b[" + strings.Join(parts, ";") + "m"
}

func makeFooterLine(width int, text string) string {
	pad := max(0, width-ParseFrame(text).Width())
	return testFooterBG + text + strings.Repeat(" ", pad) + testReset
}

func makeSelectedLine(innerW int, text string) string {
	pad := max(0, innerW-ParseFrame(text).Width())
	return testSelBG + "\x1b[1m" + text + strings.Repeat(" ", pad) + testReset
}

func makeSelectedSubLine(innerW int, text string) string {
	pad := max(0, innerW-ParseFrame(text).Width())
	return testSelBG + text + strings.Repeat(" ", pad) + testReset
}

func TestLocateDialogsPanesAndFooter(t *testing.T) {
	t.Parallel()

	// Build a 100x16 background with two side-by-side panes ([1] builds, [2] stages) and a footer.
	leftPane := makeBox("[1] builds", "2 runs", 40, testDimFG, []string{
		makeSelectedLine(38, " ▸ #557  mobile-app"),
		"   #556  mobile-app",
		"", "", "", "", "", "", "", "", "", "",
	})
	rightPane := makeBox("[2] stages", "3 stages", 60, testDimFG, []string{
		"  Build",
		"  Test",
		"  Deploy",
		"", "", "", "", "", "", "", "", "",
	})
	leftLines := strings.Split(leftPane, "\n")
	rightLines := strings.Split(rightPane, "\n")
	bgLines := make([]string, 0, len(leftLines)+2)
	bgLines = append(bgLines, strings.Repeat(" ", 100))
	for i := range leftLines {
		bgLines = append(bgLines, leftLines[i]+rightLines[i])
	}
	bgLines = append(bgLines, makeFooterLine(100, " admin · Local │ DevTeam » Frontend » mobile-app   ? help "))
	bgScreen := strings.Join(bgLines, "\n")

	// Without dialog: both panes and footer are located; dialog is absent.
	fNoDialog := ParseFrame(bgScreen)
	if _, err := LocateRegion(fNoDialog, DialogRegion("Favorites")); !errors.Is(err, ErrRegionNotFound) {
		t.Fatalf("expected ErrRegionNotFound with no dialog, got %v", err)
	}
	p1, err := LocateRegion(fNoDialog, PaneRegion("[1] builds"))
	if err != nil || p1.Outer.W != 40 {
		t.Fatalf("PaneRegion([1] builds) = (%+v, %v)", p1, err)
	}
	p2, err := LocateRegion(fNoDialog, PaneRegion("[2] stages"))
	if err != nil || p2.Outer.W != 60 {
		t.Fatalf("PaneRegion([2] stages) = (%+v, %v)", p2, err)
	}
	foot, err := LocateRegion(fNoDialog, FooterRegion())
	if err != nil || foot.Outer.Y != len(bgLines)-1 {
		t.Fatalf("FooterRegion() = (%+v, %v)", foot, err)
	}

	// Overlay Favorites dialog centered over the panes.
	dialog := makeBox("Favorites", "2 items", 56, testAccentFG, []string{
		"  > Search Favorites...",
		strings.Repeat("─", 54),
		makeSelectedLine(54, " ▸ ⚙  api-service                       Job"),
		makeSelectedSubLine(54, "      DevTeam » Backend"),
		strings.Repeat("─", 54),
		"   ⚙  mobile-app                        Job",
		"      DevTeam » Frontend",
	})
	screenWithDialog := overlayAt(bgScreen, dialog, 22, 2)
	fDialog := ParseFrame(screenWithDialog)

	dlg, err := LocateRegion(fDialog, DialogRegion("Favorites"))
	if err != nil {
		t.Fatalf("LocateRegion(Favorites) failed: %v", err)
	}
	if dlg.Outer != (Rect{X: 22, Y: 2, W: 56, H: 9}) || dlg.Right != "2 items" {
		t.Errorf("dialog region = %+v", dlg)
	}

	// Footer remains locatable even with help lines rendered beneath it.
	withExpandedHelp := screenWithDialog + "\n  ctrl+p search · f favorites · ? close help"
	fHelp := ParseFrame(withExpandedHelp)
	footHelp, err := LocateRegion(fHelp, FooterRegion())
	if err != nil {
		t.Fatalf("FooterRegion with expanded help failed: %v", err)
	}
	if got := footHelp.VisibleRowText(fHelp, footHelp.Inner.Y); !strings.Contains(got, "mobile-app") {
		t.Errorf("footer text with expanded help = %q", got)
	}
}

func TestLocateThreePaneBuildLayoutNotMisclassifiedAsDialog(t *testing.T) {
	t.Parallel()

	p1 := makeBox("[1] stages", "", 30, testDimFG, []string{"  Build", "  Test"})
	p2 := makeBox("[2] steps", "", 30, testAccentFG, []string{makeSelectedLine(28, " ▸ sh pytest"), "   archive"})
	p3 := makeBox("[3] log", "", 40, testDimFG, []string{"  12:00:01 ok", "  12:00:02 done"})
	l1, l2, l3 := strings.Split(p1, "\n"), strings.Split(p2, "\n"), strings.Split(p3, "\n")
	lines := make([]string, 0, len(l1)+1)
	for i := range l1 {
		lines = append(lines, l1[i]+l2[i]+l3[i])
	}
	lines = append(lines, makeFooterLine(100, " admin │ build #42 "))

	f := ParseFrame(strings.Join(lines, "\n"))
	// Middle pane [2] steps is inset horizontally, yet tiled side-by-side with
	// [1] stages and [3] log, so it must be classified as a pane, NOT a dialog.
	if _, err := LocateRegion(f, DialogRegion("[2] steps")); !errors.Is(err, ErrRegionNotFound) {
		t.Errorf("tiled middle pane matched DialogRegion: %v", err)
	}
	if _, err := LocateRegion(f, DialogRegion("")); !errors.Is(err, ErrRegionNotFound) {
		t.Errorf("tiled panes matched DialogRegion(\"\"): %v", err)
	}
	if r, err := LocateRegion(f, PaneRegion("[2] steps")); err != nil || r.Title != "[2] steps" {
		t.Errorf("PaneRegion([2] steps) = (%+v, %v)", r, err)
	}
}

func TestRejectMalformedBorders(t *testing.T) {
	t.Parallel()

	valid := makeBox("Favorites", "", 40, testAccentFG, []string{
		"  mobile-app",
		"  api-service",
	})
	lines := strings.Split(valid, "\n")

	t.Run("broken right wall", func(t *testing.T) {
		t.Parallel()
		broken := append([]string(nil), lines...)
		// Replace the right wall │ on interior row 1 with X.
		broken[1] = strings.TrimSuffix(broken[1], testAccentFG+"│"+testReset) + "X"
		f := ParseFrame(strings.Join(broken, "\n"))
		_, err := LocateRegion(f, DialogRegion("Favorites"))
		if !errors.Is(err, ErrRegionNotFound) || !strings.Contains(err.Error(), "malformed border") {
			t.Errorf("broken right wall error = %v, want ErrRegionNotFound with malformed border detail", err)
		}
	})

	t.Run("missing bottom border", func(t *testing.T) {
		t.Parallel()
		broken := lines[:len(lines)-1]
		f := ParseFrame(strings.Join(broken, "\n"))
		_, err := LocateRegion(f, DialogRegion("Favorites"))
		if !errors.Is(err, ErrRegionNotFound) {
			t.Errorf("missing bottom border error = %v, want ErrRegionNotFound", err)
		}
	})

	t.Run("mismatched corner styles", func(t *testing.T) {
		t.Parallel()
		broken := append([]string(nil), lines...)
		// Recolor bottom border to a different foreground color (Frankenstein frame).
		broken[len(broken)-1] = strings.ReplaceAll(broken[len(broken)-1], testAccentFG, testDimFG)
		f := ParseFrame(strings.Join(broken, "\n"))
		_, err := LocateRegion(f, DialogRegion("Favorites"))
		if !errors.Is(err, ErrRegionNotFound) || !strings.Contains(err.Error(), "mismatched corner styles") {
			t.Errorf("mismatched corner styles error = %v", err)
		}
	})
}

func TestAmbiguousRegionRejected(t *testing.T) {
	t.Parallel()

	// Two floating dialogs side-by-side (separated by >2 cols so not tiled panes).
	base := strings.Repeat(strings.Repeat(" ", 100)+"\n", 8) + makeFooterLine(100, " admin │ home ")
	d1 := makeBox("Favorites", "", 30, testAccentFG, []string{"  one", "  two"})
	d2 := makeBox("Favorites", "", 30, testAccentFG, []string{"  three", "  four"})
	raw := overlayAt(overlayAt(base, d1, 5, 2), d2, 60, 2)
	f := ParseFrame(raw)

	_, err := LocateRegion(f, DialogRegion("Favorites"))
	if !errors.Is(err, ErrRegionAmbiguous) {
		t.Fatalf("expected ErrRegionAmbiguous, got %v", err)
	}

	// Negative clause (Absent) must NOT pass when region is ambiguous.
	res := Evaluate(f, CheckSpec{
		Region:  DialogRegion("Favorites"),
		Clauses: []Clause{Absent("nonexistent")},
	})
	if res.OK || !errors.Is(res.RegionErr, ErrRegionAmbiguous) {
		t.Fatalf("Absent on ambiguous region = %+v, want failure with ErrRegionAmbiguous", res)
	}
}

func TestRegionRegexAndNestedOcclusion(t *testing.T) {
	t.Parallel()

	// Full-screen My Runs pane containing a floating Favorites dialog inside it.
	myRuns := makeBox("My Runs", "5 runs", 90, testDimFG, []string{
		"  job-a  #10  SUCCESS",
		"  job-b  #11  SUCCESS",
		"  job-c  #12  FAILURE",
		"  job-d  #13  SUCCESS",
		"  job-e  #14  SUCCESS",
		"  job-f  #15  SUCCESS",
		"  job-g  #16  SUCCESS",
	}) + "\n" + makeFooterLine(90, " admin │ My Runs ")

	fav := makeBox("Favorites", "1 item", 44, testAccentFG, []string{
		makeSelectedLine(42, " ▸ ⚙  secret-fav                   Job"),
		makeSelectedSubLine(42, "      DevTeam » Frontend"),
	})
	raw := overlayAt(myRuns, fav, 23, 2)
	f := ParseFrame(raw)

	// DialogRegion("") finds only Favorites, not the enclosing My Runs pane.
	dlg, err := LocateRegion(f, DialogRegion(""))
	if err != nil || dlg.Title != "Favorites" {
		t.Fatalf("DialogRegion(\"\") = (%+v, %v), want Favorites", dlg, err)
	}

	// DialogRegionRegex works too.
	dlgRe, err := LocateRegion(f, DialogRegionRegex(regexp.MustCompile(`^Fav`)))
	if err != nil || dlgRe.Title != "Favorites" {
		t.Fatalf("DialogRegionRegex = (%+v, %v)", dlgRe, err)
	}

	// Text inside the overlaid Favorites dialog must NOT satisfy Present inside My Runs pane.
	res := Evaluate(f, CheckSpec{
		Region:  PaneRegion("My Runs"),
		Clauses: []Clause{Present("secret-fav")},
	})
	if res.OK {
		t.Fatal("occluded dialog text falsely matched background My Runs pane")
	}
}

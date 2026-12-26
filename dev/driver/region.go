package driver

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	// ErrRegionNotFound reports that the requested dialog, pane, or footer was
	// not located in the frame (or its border was malformed).
	ErrRegionNotFound = errors.New("region not found")
	// ErrRegionAmbiguous reports that more than one rendered region matched the
	// requested RegionSpec.
	ErrRegionAmbiguous = errors.New("region ambiguous")
	// ErrAssertionFailed reports that one or more assertion clauses failed.
	ErrAssertionFailed = errors.New("assertion failed")
)

// RegionKind selects which rendered surface of a terminal frame to inspect.
type RegionKind uint8

const (
	RegionScreen RegionKind = iota
	RegionFooter
	RegionDialog
	RegionPane
	RegionRect
)

// RegionSpec describes which region of a Frame to locate.
type RegionSpec struct {
	Kind         RegionKind
	Title        string
	TitlePattern *regexp.Regexp
	Rect         Rect
}

// ScreenRegion targets the entire parsed terminal frame.
func ScreenRegion() RegionSpec {
	return RegionSpec{Kind: RegionScreen}
}

// FooterRegion targets the rendered footer bar (breadcrumb + toast + help badge).
func FooterRegion() RegionSpec {
	return RegionSpec{Kind: RegionFooter}
}

// DialogRegion targets an intact, unoccluded framed dialog with the exact title.
// Passing an empty title matches the sole open dialog on screen.
func DialogRegion(title string) RegionSpec {
	return RegionSpec{Kind: RegionDialog, Title: title}
}

// DialogRegionRegex targets an intact, unoccluded framed dialog whose title matches re.
func DialogRegionRegex(re *regexp.Regexp) RegionSpec {
	return RegionSpec{Kind: RegionDialog, TitlePattern: re}
}

// PaneRegion targets an intact framed pane with the exact title.
// Passing an empty title matches the sole pane on screen.
func PaneRegion(title string) RegionSpec {
	return RegionSpec{Kind: RegionPane, Title: title}
}

// PaneRegionRegex targets an intact framed pane whose title matches re.
func PaneRegionRegex(re *regexp.Regexp) RegionSpec {
	return RegionSpec{Kind: RegionPane, TitlePattern: re}
}

// RectRegion targets an explicit 0-based cell rectangle.
func RectRegion(r Rect) RegionSpec {
	return RegionSpec{Kind: RegionRect, Rect: r}
}

// String returns a concise label for r suitable for diagnostics and transcripts.
func (r RegionSpec) String() string {
	switch r.Kind {
	case RegionScreen:
		return "screen"
	case RegionFooter:
		return "footer"
	case RegionDialog:
		switch {
		case r.TitlePattern != nil:
			return fmt.Sprintf("dialog(/%s/)", r.TitlePattern.String())
		case r.Title != "":
			return fmt.Sprintf("dialog(%q)", r.Title)
		default:
			return "dialog(*)"
		}
	case RegionPane:
		switch {
		case r.TitlePattern != nil:
			return fmt.Sprintf("pane(/%s/)", r.TitlePattern.String())
		case r.Title != "":
			return fmt.Sprintf("pane(%q)", r.Title)
		default:
			return "pane(*)"
		}
	case RegionRect:
		return fmt.Sprintf("rect(%s)", r.Rect)
	default:
		return "unknown"
	}
}

type regionOcclusion struct {
	title string
	rect  Rect
}

// FramedBox is an intact framed dialog or pane parsed from border geometry.
type FramedBox struct {
	Title       string
	Note        string
	Right       string
	BottomRight string
	Rect        Rect
	Inner       Rect
	BorderStyle Style
	Parent      int
	OccludedBy  []Rect
	occlusions  []regionOcclusion
	IsDialog    bool
	IsPane      bool
}

// MalformedBorder records a partial or corrupted frame border discovered while
// scanning a Frame, used to produce actionable region-not-found diagnostics.
type MalformedBorder struct {
	Row    int
	Col    int
	Title  string
	Reason string
}

// ResolvedRegion is a concrete region located within one Frame.
type ResolvedRegion struct {
	Spec        RegionSpec
	Outer       Rect
	Inner       Rect
	Title       string
	Note        string
	Right       string
	BottomRight string
	SurfaceBG   Color
	OccludedBy  []Rect
	occlusions  []regionOcclusion
	IsFramed    bool
}

// SelectedBand is one contiguous highlighted/selected item inside a region.
// Multi-line items (such as 2-line Favorites / Global Search rows) are grouped
// into a single band.
type SelectedBand struct {
	StartRow   int
	EndRow     int
	BG         Color
	Reverse    bool
	HasPointer bool
	HasBold    bool
	Lines      []string
	Text       string
}

type borderGlyphs struct {
	tl, tr, bl, br string
}

var borderStyles = []borderGlyphs{
	{tl: "╭", tr: "╮", bl: "╰", br: "╯"},
	{tl: "┌", tr: "┐", bl: "└", br: "┘"},
}

func isCornerGlyph(s string) bool {
	switch s {
	case "╭", "╮", "╰", "╯", "┌", "┐", "└", "┘":
		return true
	default:
		return false
	}
}

// LocateBoxes finds every intact framed box (dialog or pane) in f by verifying
// matching corners, intact walls, consistent corner styles, and top/bottom rules.
// Malformed frames are rejected and returned separately for diagnostics.
func LocateBoxes(f *Frame) ([]FramedBox, []MalformedBorder) {
	if f == nil || f.width < 4 || f.height < 3 {
		return nil, nil
	}

	var boxes []FramedBox
	var malformed []MalformedBorder

	for y := 0; y <= f.height-3; y++ {
		row := f.rows[y]
		for x := 0; x <= f.width-4; x++ {
			c := row[x]
			if c.Continuation {
				continue
			}
			var bg borderGlyphs
			matched := false
			for _, candidate := range borderStyles {
				if c.Text == candidate.tl {
					bg = candidate
					matched = true
					break
				}
			}
			if !matched {
				continue
			}

			box, bad := tryParseBox(f, x, y, bg)
			if box != nil {
				boxes = append(boxes, *box)
			} else if bad != nil {
				malformed = append(malformed, *bad)
			}
		}
	}

	classifyBoxes(f, boxes)
	malformed = append(malformed, scanPartialTopBorders(f, boxes, malformed)...)
	return boxes, malformed
}

func scanPartialTopBorders(f *Frame, boxes []FramedBox, existing []MalformedBorder) []MalformedBorder {
	// Detect half-drawn top borders whose top-left corner was covered by an
	// overlay (e.g. "─ Favorites ────╮"), without matching ordinary body text.
	var found []MalformedBorder
	for y := range f.height {
		row := f.rows[y]
		for x2 := 3; x2 < f.width; x2++ {
			c := row[x2]
			if c.Continuation || (c.Text != "╮" && c.Text != "┐") {
				continue
			}
			// Skip top-right corners already owned by an intact box.
			owned := false
			for i := range boxes {
				if boxes[i].Rect.Y == y && boxes[i].Rect.Right()-1 == x2 {
					owned = true
					break
				}
			}
			if owned {
				continue
			}
			// Must have at least one ─ immediately left of the corner.
			if row[x2-1].Continuation || row[x2-1].Text != "─" {
				continue
			}
			// Scan left until a corner glyph, left edge, or non-border gap.
			start := x2 - 1
			hasLeftCorner := false
			for start > 0 {
				prev := row[start-1]
				if prev.Continuation {
					break
				}
				if prev.Text == "╭" || prev.Text == "┌" {
					hasLeftCorner = true
					break
				}
				if isCornerGlyph(prev.Text) || prev.Text == "│" {
					break
				}
				start--
			}
			if hasLeftCorner {
				// Already handled by tryParseBox from the top-left corner.
				continue
			}
			// Require a ─ rule to the left of the title segment as well so plain
			// text ending in "─╮" is never misclassified as a partial border.
			firstDash := -1
			for col := start; col < x2; col++ {
				if !row[col].Continuation && row[col].Text == "─" {
					firstDash = col
					break
				}
			}
			if firstDash < 0 || firstDash >= x2-2 {
				continue
			}
			segs := scanBorderSegments(f, firstDash-1, y, x2)
			if len(segs) == 0 {
				continue
			}
			title := segs[0].text
			// Must have at least one ─ after the title before ╮.
			if segs[0].end >= (x2 - firstDash) {
				continue
			}
			dup := false
			for _, mb := range existing {
				if mb.Row == y && mb.Title == title {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			found = append(found, MalformedBorder{
				Row:    y,
				Col:    firstDash,
				Title:  title,
				Reason: fmt.Sprintf("partial top border missing top-left corner before %s at row %d col %d", c.Text, y, x2),
			})
		}
	}
	return found
}

func tryParseBox(f *Frame, x, y int, bg borderGlyphs) (*FramedBox, *MalformedBorder) {
	topRow := f.rows[y]
	tlStyle := topRow[x].Style

	// Scan right on row y for the matching top-right corner. Stop on any other
	// corner glyph so broken adjacent panes cannot merge into one Frankenstein box.
	x2 := -1
	for c := x + 1; c < f.width; c++ {
		cell := topRow[c]
		if cell.Continuation {
			continue
		}
		if cell.Text == bg.tr {
			if c-x+1 >= 4 {
				x2 = c
			}
			break
		}
		if isCornerGlyph(cell.Text) {
			break
		}
	}

	previewTitle := extractBorderTitleHint(f, x, y, x2)

	if x2 < 0 {
		if previewTitle != "" {
			return nil, &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("missing top-right corner %s on row %d", bg.tr, y),
			}
		}
		return nil, nil
	}

	// Both dialogshell and block.RenderFrame start top borders with ╭─.
	if topRow[x+1].Continuation || topRow[x+1].Text != "─" {
		if previewTitle != "" {
			return nil, &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("top border missing horizontal rule after %s at row %d col %d", bg.tl, y, x+1),
			}
		}
		return nil, nil
	}

	// Verify corner foreground/background consistency on top row.
	if topRow[x2].Style.FG != tlStyle.FG || topRow[x2].Style.BG != tlStyle.BG {
		return nil, &MalformedBorder{
			Row: y, Col: x, Title: previewTitle,
			Reason: fmt.Sprintf("mismatched top corner styles (%s vs %s)", tlStyle, topRow[x2].Style),
		}
	}

	// Scan down the left wall for the matching bottom-left corner.
	y2 := -1
	var leftWallBreak *MalformedBorder
	for r := y + 1; r < f.height; r++ {
		cell := f.rows[r][x]
		if cell.Continuation {
			leftWallBreak = &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("left wall broken by wide-char continuation at row %d col %d", r, x),
			}
			break
		}
		if cell.Text == bg.bl {
			if r-y+1 >= 3 {
				y2 = r
			}
			break
		}
		if cell.Text != "│" {
			leftWallBreak = &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("left wall broken at row %d col %d (got %q)", r, x, cell.Text),
			}
			break
		}
	}
	if y2 < 0 {
		if leftWallBreak != nil {
			return nil, leftWallBreak
		}
		return nil, &MalformedBorder{
			Row: y, Col: x, Title: previewTitle,
			Reason: fmt.Sprintf("missing bottom-left corner %s in col %d", bg.bl, x),
		}
	}

	// Verify bottom-right corner and corner style consistency.
	blCell := f.rows[y2][x]
	brCell := f.rows[y2][x2]
	if brCell.Continuation || brCell.Text != bg.br {
		return nil, &MalformedBorder{
			Row: y, Col: x, Title: previewTitle,
			Reason: fmt.Sprintf("missing bottom-right corner %s at row %d col %d (got %q)", bg.br, y2, x2, brCell.Text),
		}
	}
	if blCell.Style.FG != tlStyle.FG || blCell.Style.BG != tlStyle.BG ||
		brCell.Style.FG != tlStyle.FG || brCell.Style.BG != tlStyle.BG {
		return nil, &MalformedBorder{
			Row: y, Col: x, Title: previewTitle,
			Reason: fmt.Sprintf("mismatched corner styles (top-left %s, bottom-left %s, bottom-right %s)", tlStyle, blCell.Style, brCell.Style),
		}
	}

	// Verify intact right wall.
	for r := y + 1; r < y2; r++ {
		cell := f.rows[r][x2]
		if cell.Continuation || cell.Text != "│" {
			return nil, &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("right wall broken at row %d col %d (got %q)", r, x2, cell.Text),
			}
		}
	}

	// Verify intact bottom border: must begin with ╰─, end with ─╯, and contain
	// no stray corner characters inside.
	botRow := f.rows[y2]
	if botRow[x+1].Continuation || botRow[x+1].Text != "─" ||
		botRow[x2-1].Continuation || botRow[x2-1].Text != "─" {
		return nil, &MalformedBorder{
			Row: y, Col: x, Title: previewTitle,
			Reason: fmt.Sprintf("bottom border missing horizontal rule at row %d", y2),
		}
	}
	for c := x + 1; c < x2; c++ {
		if !botRow[c].Continuation && isCornerGlyph(botRow[c].Text) {
			return nil, &MalformedBorder{
				Row: y, Col: x, Title: previewTitle,
				Reason: fmt.Sprintf("bottom border interrupted by %q at row %d col %d", botRow[c].Text, y2, c),
			}
		}
	}

	title, note, right := parseTopBorderMeta(f, x, y, x2)
	bottomRight := parseBottomBorderMeta(f, x, y2, x2)

	outer := Rect{X: x, Y: y, W: x2 - x + 1, H: y2 - y + 1}
	inner := Rect{X: x + 1, Y: y + 1, W: outer.W - 2, H: outer.H - 2}

	return &FramedBox{
		Title:       title,
		Note:        note,
		Right:       right,
		BottomRight: bottomRight,
		Rect:        outer,
		Inner:       inner,
		BorderStyle: tlStyle,
		Parent:      -1,
	}, nil
}

type borderSegment struct {
	start int // offset relative to x+1
	end   int // exclusive offset relative to x+1
	text  string
}

func scanBorderSegments(f *Frame, x, y, x2 int) []borderSegment {
	innerW := x2 - x - 1
	if innerW <= 0 {
		return nil
	}
	var segs []borderSegment
	inSeg := false
	segStart := 0
	var buf strings.Builder

	flush := func(end int) {
		if !inSeg {
			return
		}
		text := strings.TrimSpace(buf.String())
		if text != "" {
			segs = append(segs, borderSegment{start: segStart, end: end, text: text})
		}
		buf.Reset()
		inSeg = false
	}

	row := f.rows[y]
	for off := range innerW {
		c := row[x+1+off]
		if c.Continuation {
			continue
		}
		if c.Text == "─" {
			flush(off)
			continue
		}
		if !inSeg {
			inSeg = true
			segStart = off
		}
		buf.WriteString(c.Text)
	}
	flush(innerW)
	return segs
}

func parseTopBorderMeta(f *Frame, x, y, x2 int) (title, note, right string) {
	innerW := x2 - x - 1
	segs := scanBorderSegments(f, x, y, x2)
	if len(segs) == 0 {
		return "", "", ""
	}

	// Single segment near the right edge (with leading dashes > 1) is a right readout.
	if len(segs) == 1 {
		s := segs[0]
		if s.start > 1 && s.end == innerW-1 {
			return "", "", s.text
		}
		return s.text, "", ""
	}

	title = segs[0].text
	lastIdx := len(segs) - 1
	if segs[lastIdx].end == innerW-1 && segs[lastIdx].start > segs[0].end {
		// Check if there are 2 segments separated by only a single ─ (Title ─ Note).
		if len(segs) == 2 && segs[1].start-segs[0].end == 1 {
			note = segs[1].text
		} else {
			right = segs[lastIdx].text
			if len(segs) >= 3 && segs[1].start-segs[0].end == 1 {
				note = segs[1].text
			}
		}
	} else if len(segs) >= 2 && segs[1].start-segs[0].end == 1 {
		note = segs[1].text
	}
	return title, note, right
}

func parseBottomBorderMeta(f *Frame, x, y2, x2 int) string {
	segs := scanBorderSegments(f, x, y2, x2)
	if len(segs) == 0 {
		return ""
	}
	return segs[len(segs)-1].text
}

func extractBorderTitleHint(f *Frame, x, y, x2 int) string {
	// Require the frame rule immediately after the top-left corner so stray
	// corner glyphs in body text are never mistaken for malformed headers.
	if x+1 >= f.width || f.rows[y][x+1].Continuation || f.rows[y][x+1].Text != "─" {
		return ""
	}
	end := x2
	if end < 0 {
		end = min(f.width, x+60)
		for col := x + 1; col < end; col++ {
			c := f.rows[y][col]
			if !c.Continuation && isCornerGlyph(c.Text) {
				end = col
				break
			}
		}
	}
	if end <= x+2 {
		return ""
	}
	segs := scanBorderSegments(f, x, y, end)
	if len(segs) == 0 {
		return ""
	}
	// If only one segment exists and it sits flush-right next to ─╮, it is a
	// right-side readout rather than a title.
	innerW := end - x - 1
	if x2 > 0 && len(segs) == 1 && segs[0].start > 1 && segs[0].end == innerW-1 {
		return ""
	}
	return segs[0].text
}

func classifyBoxes(f *Frame, boxes []FramedBox) {
	if len(boxes) == 0 {
		return
	}

	// Determine smallest enclosing parent box and record occlusion rectangles.
	for i := range boxes {
		parent := -1
		parentArea := 0
		for j := range boxes {
			if i == j {
				continue
			}
			if boxes[j].Rect.ContainsRect(boxes[i].Rect) {
				area := boxes[j].Rect.W * boxes[j].Rect.H
				if parent < 0 || area < parentArea {
					parent = j
					parentArea = area
				}
			}
		}
		boxes[i].Parent = parent
		if parent >= 0 {
			boxes[parent].OccludedBy = append(boxes[parent].OccludedBy, boxes[i].Rect)
			boxes[parent].occlusions = append(boxes[parent].occlusions, regionOcclusion{
				title: boxes[i].Title,
				rect:  boxes[i].Rect,
			})
		}
	}

	// Also detect partially overlapping boxes (e.g. a modal starting at y=2 whose
	// vertical walls cut across a background pane's top border at y=5).
	for i := range boxes {
		for j := i + 1; j < len(boxes); j++ {
			ri, rj := boxes[i].Rect, boxes[j].Rect
			if !ri.Intersects(rj) || ri.ContainsRect(rj) || rj.ContainsRect(ri) {
				continue
			}
			over, under := j, i
			iOver := boxWallCrossesHorizontalEdge(f, ri, rj)
			jOver := boxWallCrossesHorizontalEdge(f, rj, ri)
			switch {
			case iOver && !jOver:
				over, under = i, j
			case jOver && !iOver:
				over, under = j, i
			default:
				// Tie-breaker: a horizontally inset modal sits over a wider edge-anchored pane.
				iInset := ri.X > 0 && ri.Right() < f.width
				jInset := rj.X > 0 && rj.Right() < f.width
				if iInset && !jInset {
					over, under = i, j
				} else if jInset && !iInset {
					over, under = j, i
				} else if ri.W*ri.H < rj.W*rj.H {
					over, under = i, j
				}
			}
			boxes[under].OccludedBy = append(boxes[under].OccludedBy, boxes[over].Rect)
			boxes[under].occlusions = append(boxes[under].occlusions, regionOcclusion{
				title: boxes[over].Title,
				rect:  boxes[over].Rect,
			})
		}
	}

	footerRow, hasFooter := detectFooterRow(f, boxes)

	for i := range boxes {
		b := &boxes[i]
		occluded := len(b.OccludedBy) > 0
		hasTiledSibling := false
		for j := range boxes {
			if i == j || boxes[j].Parent != b.Parent {
				continue
			}
			o := boxes[j].Rect
			vertOverlap := b.Rect.Y < o.Bottom() && o.Y < b.Rect.Bottom()
			if !vertOverlap {
				continue
			}
			gapLeft := b.Rect.X - o.Right()
			gapRight := o.X - b.Rect.Right()
			if (gapLeft >= 0 && gapLeft <= 2) || (gapRight >= 0 && gapRight <= 2) {
				hasTiledSibling = true
				break
			}
		}

		inset := b.Rect.X > 0 && b.Rect.Right() < f.width
		standaloneFull := len(boxes) == 1 && !hasFooter && b.Rect.X == 0 && b.Rect.Right() == f.width
		narrowOverlay := len(boxes) == 1 && hasFooter && b.Rect.Y >= 2 && b.Rect.Bottom() < footerRow

		b.IsDialog = !occluded && (b.Parent >= 0 || (inset && !hasTiledSibling) || standaloneFull || narrowOverlay)
		b.IsPane = b.Parent < 0 && (!inset || hasTiledSibling || standaloneFull)
	}
}

// boxWallCrossesHorizontalEdge reports whether upper's intact vertical walls
// cut through lower's top or bottom horizontal border.
func boxWallCrossesHorizontalEdge(f *Frame, upper, lower Rect) bool {
	edges := [2]int{lower.Y, lower.Bottom() - 1}
	walls := [2]int{upper.X, upper.Right() - 1}
	for _, y := range edges {
		if y <= upper.Y || y >= upper.Bottom()-1 {
			continue
		}
		for _, x := range walls {
			if x <= lower.X || x >= lower.Right()-1 {
				continue
			}
			if c, ok := f.Cell(y, x); ok && !c.Continuation && c.Text == "│" {
				return true
			}
		}
	}
	return false
}

func detectFooterRow(f *Frame, boxes []FramedBox) (int, bool) {
	if f == nil || f.width == 0 || f.height == 0 {
		return -1, false
	}

	inAnyBox := func(row int) bool {
		for i := range boxes {
			if row >= boxes[i].Rect.Y && row < boxes[i].Rect.Bottom() {
				return true
			}
		}
		return false
	}

	// Look from the bottom up for a styled full-width JenkTui footer bar
	// (handles both collapsed help at row H-1 and expanded `?` help where help
	// lines render below the styled footer bar). Requires JenkTui footer chrome
	// (`│` divider or `? help` badge) so a coloured shell prompt never matches.
	for r := f.height - 1; r >= 0; r-- {
		if inAnyBox(r) {
			continue
		}
		nonDefaultBG := 0
		nonSpace := 0
		hasDivider := false
		for col := range f.width {
			c := f.rows[r][col]
			if !c.Style.BG.IsDefault() {
				nonDefaultBG++
			}
			if !c.Continuation && c.Text != " " && c.Text != "" {
				nonSpace++
				if c.Text == "│" {
					hasDivider = true
				}
			}
		}
		if nonSpace == 0 || nonDefaultBG*100 < f.width*80 {
			continue
		}
		if hasDivider || strings.Contains(f.RowText(r), "? help") {
			return r, true
		}
	}
	return -1, false
}

// hasAppAnchor reports whether f contains a recognisable JenkTui surface:
// either a styled footer bar or an intact titled app pane/dialog.
func hasAppAnchor(f *Frame) bool {
	if f == nil || f.width == 0 || f.height == 0 {
		return false
	}
	boxes, _ := LocateBoxes(f)
	if _, ok := detectFooterRow(f, boxes); ok {
		return true
	}
	for i := range boxes {
		if boxes[i].Title != "" {
			return true
		}
	}
	return false
}

// LocateRegion resolves spec against a single parsed Frame.
// Missing or ambiguous regions return ErrRegionNotFound or ErrRegionAmbiguous.
func LocateRegion(f *Frame, spec RegionSpec) (ResolvedRegion, error) {
	if f == nil || f.width == 0 || f.height == 0 {
		return ResolvedRegion{}, fmt.Errorf("%w: empty frame while locating %s", ErrRegionNotFound, spec)
	}

	switch spec.Kind {
	case RegionScreen:
		b := f.Bounds()
		return ResolvedRegion{
			Spec:  spec,
			Outer: b,
			Inner: b,
		}, nil

	case RegionRect:
		r := spec.Rect
		if r.Empty() || r.X < 0 || r.Y < 0 || r.Right() > f.width || r.Bottom() > f.height {
			return ResolvedRegion{}, fmt.Errorf("%w: rect %s out of frame bounds %dx%d", ErrRegionNotFound, r, f.width, f.height)
		}
		return ResolvedRegion{
			Spec:  spec,
			Outer: r,
			Inner: r,
		}, nil

	case RegionFooter:
		boxes, _ := LocateBoxes(f)
		row, ok := detectFooterRow(f, boxes)
		if !ok {
			return ResolvedRegion{}, fmt.Errorf("%w: %s", ErrRegionNotFound, spec)
		}
		r := Rect{X: 0, Y: row, W: f.width, H: 1}
		return ResolvedRegion{
			Spec:  spec,
			Outer: r,
			Inner: r,
		}, nil

	case RegionDialog, RegionPane:
		boxes, malformed := LocateBoxes(f)
		var matches []FramedBox
		var candidates []FramedBox
		for _, b := range boxes {
			if spec.Kind == RegionDialog && !b.IsDialog {
				continue
			}
			if spec.Kind == RegionPane && !b.IsPane {
				continue
			}
			candidates = append(candidates, b)
			if boxMatchesSpec(b, spec) {
				matches = append(matches, b)
			}
		}

		if len(matches) == 0 {
			return ResolvedRegion{}, fmt.Errorf("%w: %s%s", ErrRegionNotFound, spec, describeMissingBox(spec, candidates, malformed))
		}
		if len(matches) > 1 {
			parts := make([]string, len(matches))
			for i, m := range matches {
				parts[i] = fmt.Sprintf("%q at %s", m.Title, m.Rect)
			}
			return ResolvedRegion{}, fmt.Errorf("%w: %s matched %d regions: %s", ErrRegionAmbiguous, spec, len(matches), strings.Join(parts, ", "))
		}
		m := matches[0]
		return ResolvedRegion{
			Spec:        spec,
			Outer:       m.Rect,
			Inner:       m.Inner,
			Title:       m.Title,
			Note:        m.Note,
			Right:       m.Right,
			BottomRight: m.BottomRight,
			SurfaceBG:   m.BorderStyle.BG,
			OccludedBy:  m.OccludedBy,
			occlusions:  m.occlusions,
			IsFramed:    true,
		}, nil

	default:
		return ResolvedRegion{}, fmt.Errorf("%w: unsupported region kind %d", ErrInvalidArg, spec.Kind)
	}
}

func titleMatchesSpec(title string, spec RegionSpec) bool {
	if spec.TitlePattern != nil {
		return spec.TitlePattern.MatchString(title)
	}
	if spec.Title == "" {
		return true
	}
	return title == spec.Title
}

func boxMatchesSpec(b FramedBox, spec RegionSpec) bool {
	return titleMatchesSpec(b.Title, spec)
}

func describeMissingBox(spec RegionSpec, candidates []FramedBox, malformed []MalformedBorder) string {
	var notes []string
	for _, mb := range malformed {
		if spec.Title == "" || mb.Title == spec.Title || (spec.TitlePattern != nil && spec.TitlePattern.MatchString(mb.Title)) {
			notes = append(notes, fmt.Sprintf("malformed border for %q at row=%d col=%d: %s", mb.Title, mb.Row, mb.Col, mb.Reason))
		}
	}
	if len(candidates) > 0 {
		open := make([]string, len(candidates))
		for i, c := range candidates {
			open[i] = fmt.Sprintf("%q at %s", c.Title, c.Rect)
		}
		kindName := "panes"
		if spec.Kind == RegionDialog {
			kindName = "dialogs"
		}
		notes = append(notes, fmt.Sprintf("visible %s: [%s]", kindName, strings.Join(open, ", ")))
	}
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

// VisibleIntervals returns the unoccluded horizontal column spans [x0, x1) on
// row inside r.Inner.
func (r ResolvedRegion) VisibleIntervals(row int) [][2]int {
	if row < r.Inner.Y || row >= r.Inner.Bottom() || r.Inner.Empty() {
		return nil
	}
	intervals := [][2]int{{r.Inner.X, r.Inner.Right()}}
	for _, occ := range r.OccludedBy {
		if row < occ.Y || row >= occ.Bottom() {
			continue
		}
		var next [][2]int
		for _, iv := range intervals {
			if occ.Right() <= iv[0] || occ.X >= iv[1] {
				next = append(next, iv)
				continue
			}
			if occ.X > iv[0] {
				next = append(next, [2]int{iv[0], occ.X})
			}
			if occ.Right() < iv[1] {
				next = append(next, [2]int{occ.Right(), iv[1]})
			}
		}
		intervals = next
	}
	return intervals
}

// VisibleRowText returns the right-trimmed visible plain text on row inside r.Inner.
func (r ResolvedRegion) VisibleRowText(f *Frame, row int) string {
	intervals := r.VisibleIntervals(row)
	if len(intervals) == 0 {
		return ""
	}
	var b strings.Builder
	for i, iv := range intervals {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(f.RowTextRange(row, iv[0], iv[1]))
	}
	return strings.TrimRight(b.String(), " ")
}

// SelectedItems returns all visually highlighted/selected row bands inside r.Inner.
// A row counts as highlighted when at least 80% of its visible interior columns
// share a uniform non-surface background color or reverse-video emphasis.
// Consecutive highlighted rows sharing the same highlight style are grouped into
// one SelectedBand (supporting 2-line rows like Favorites and Global Search).
func (r ResolvedRegion) SelectedItems(f *Frame) []SelectedBand {
	if f == nil || r.Inner.Empty() {
		return nil
	}

	type rowHighlight struct {
		row        int
		bg         Color
		reverse    bool
		hasPointer bool
		hasBold    bool
		text       string
	}

	var rows []rowHighlight
	for row := r.Inner.Y; row < r.Inner.Bottom(); row++ {
		intervals := r.VisibleIntervals(row)
		if len(intervals) == 0 {
			continue
		}

		totalCols := 0
		nonSpace := 0
		allDividers := true
		reverseCols := 0
		hasPointer := false
		hasBold := false
		bgCounts := make(map[Color]int, 4)

		for _, iv := range intervals {
			for col := iv[0]; col < iv[1]; col++ {
				c := f.rows[row][col]
				totalCols++
				if c.Style.Emphasis.Has(EmphasisReverse) {
					reverseCols++
				}
				if !c.Style.BG.IsDefault() && c.Style.BG != r.SurfaceBG {
					bgCounts[c.Style.BG]++
				}
				if !c.Continuation && c.Text != " " && c.Text != "" {
					nonSpace++
					if c.Text != "─" {
						allDividers = false
					}
					if c.Text == "▸" {
						hasPointer = true
					}
					if c.Style.Emphasis.Has(EmphasisBold) {
						hasBold = true
					}
				}
			}
		}

		if totalCols == 0 || (nonSpace > 0 && allDividers) {
			continue
		}

		var domBG Color
		domCount := 0
		for bg, n := range bgCounts {
			if n > domCount {
				domBG = bg
				domCount = n
			}
		}

		bgSelected := domCount > 0 && domCount*100 >= totalCols*80
		revSelected := reverseCols > 0 && reverseCols*100 >= totalCols*80
		if !bgSelected && !revSelected {
			continue
		}

		rows = append(rows, rowHighlight{
			row:        row,
			bg:         domBG,
			reverse:    revSelected && !bgSelected,
			hasPointer: hasPointer,
			hasBold:    hasBold,
			text:       r.VisibleRowText(f, row),
		})
	}

	var bands []SelectedBand
	for _, rh := range rows {
		if len(bands) > 0 {
			prev := &bands[len(bands)-1]
			if rh.row == prev.EndRow+1 && rh.bg == prev.BG && rh.reverse == prev.Reverse {
				prev.EndRow = rh.row
				prev.HasPointer = prev.HasPointer || rh.hasPointer
				prev.HasBold = prev.HasBold || rh.hasBold
				prev.Lines = append(prev.Lines, rh.text)
				prev.Text = strings.Join(prev.Lines, "\n")
				continue
			}
		}
		bands = append(bands, SelectedBand{
			StartRow:   rh.row,
			EndRow:     rh.row,
			BG:         rh.bg,
			Reverse:    rh.reverse,
			HasPointer: rh.hasPointer,
			HasBold:    rh.hasBold,
			Lines:      []string{rh.text},
			Text:       rh.text,
		})
	}
	return bands
}

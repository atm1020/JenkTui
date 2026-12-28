package driver

import (
	"fmt"
	"strings"
)

// SnapshotSchemaVersion is the schema version written to snapshot metadata files.
const SnapshotSchemaVersion = 1

// MaxReportedCellDiffs caps the number of individual cell differences retained
// in SnapshotResult.Diffs while TotalDiffs always counts every differing cell.
const MaxReportedCellDiffs = 128

// CellDiffKind classifies a single cell mismatch between expected and actual frames.
type CellDiffKind string

const (
	DiffText   CellDiffKind = "text"
	DiffStyle  CellDiffKind = "style"
	DiffWidth  CellDiffKind = "width"
	DiffBorder CellDiffKind = "border"
)

// SnapshotMask exempts a documented dynamic cell rectangle (such as a clock or
// build number) from visual snapshot comparison. Coordinates are 0-based and
// relative to the compared region frame.
type SnapshotMask struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	Reason string `json:"reason"`
}

// Rect returns the mask's 0-based cell rectangle.
func (m SnapshotMask) Rect() Rect {
	return Rect{X: m.X, Y: m.Y, W: m.W, H: m.H}
}

// Validate checks that a mask is explicit, documented, non-empty, in bounds for
// a frame of size (frameW, frameH), and does not cover the entire frame.
func (m SnapshotMask) Validate(frameW, frameH int) error {
	if strings.TrimSpace(m.Reason) == "" {
		return fmt.Errorf("%w: snapshot mask requires a non-empty reason", ErrInvalidArg)
	}
	if m.X < 0 || m.Y < 0 || m.W <= 0 || m.H <= 0 {
		return fmt.Errorf("%w: snapshot mask %s has invalid rectangle (must have x>=0, y>=0, w>0, h>0)", ErrInvalidArg, m.Rect())
	}
	if frameW > 0 && frameH > 0 {
		bounds := Rect{X: 0, Y: 0, W: frameW, H: frameH}
		if !bounds.ContainsRect(m.Rect()) {
			return fmt.Errorf("%w: snapshot mask %s (%q) exceeds frame bounds %dx%d", ErrInvalidArg, m.Rect(), m.Reason, frameW, frameH)
		}
		if m.W*m.H >= frameW*frameH {
			return fmt.Errorf("%w: snapshot mask %s (%q) cannot mask the entire %dx%d frame", ErrInvalidArg, m.Rect(), m.Reason, frameW, frameH)
		}
	}
	return nil
}

// ValidateMasks validates all masks against a frame of size (frameW, frameH)
// and ensures their union does not mask the entire frame.
func ValidateMasks(masks []SnapshotMask, frameW, frameH int) error {
	for i, m := range masks {
		if err := m.Validate(frameW, frameH); err != nil {
			return fmt.Errorf("mask[%d]: %w", i, err)
		}
	}
	if len(masks) > 0 && frameW > 0 && frameH > 0 {
		masked := 0
		for row := range frameH {
			for col := range frameW {
				if isMasked(masks, col, row) {
					masked++
				}
			}
		}
		if masked >= frameW*frameH {
			return fmt.Errorf("%w: snapshot masks cannot cover the entire %dx%d frame", ErrInvalidArg, frameW, frameH)
		}
	}
	return nil
}

func isMasked(masks []SnapshotMask, col, row int) bool {
	for _, m := range masks {
		if m.Rect().Contains(col, row) {
			return true
		}
	}
	return false
}

// CellDiff describes one unmasked cell where expected and actual frames differ.
type CellDiff struct {
	Row      int          `json:"row"`
	Col      int          `json:"col"`
	Kind     CellDiffKind `json:"kind"`
	Expected Cell         `json:"expected"`
	Actual   Cell         `json:"actual"`
}

// SnapshotEvidence records the artifact paths written on a snapshot mismatch.
type SnapshotEvidence struct {
	Dir          string `json:"dir"`
	ExpectedTxt  string `json:"expected_txt"`
	ExpectedANSI string `json:"expected_ansi"`
	ActualTxt    string `json:"actual_txt"`
	ActualANSI   string `json:"actual_ansi"`
	DiffTxt      string `json:"diff_txt"`
	DiffANSI     string `json:"diff_ansi"`
	SummaryJSON  string `json:"summary_json"`
}

// SnapshotResult is the outcome of a cell-aware snapshot comparison.
type SnapshotResult struct {
	Name         string            `json:"name"`
	Match        bool              `json:"match"`
	Updated      bool              `json:"updated,omitempty"`
	SizeMismatch bool              `json:"size_mismatch,omitempty"`
	ExpectedW    int               `json:"expected_w"`
	ExpectedH    int               `json:"expected_h"`
	ActualW      int               `json:"actual_w"`
	ActualH      int               `json:"actual_h"`
	MaskedCells  int               `json:"masked_cells"`
	TotalDiffs   int               `json:"total_diffs"`
	BorderDiffs  int               `json:"border_diffs,omitempty"`
	StyleDiffs   int               `json:"style_diffs,omitempty"`
	TextDiffs    int               `json:"text_diffs,omitempty"`
	WidthDiffs   int               `json:"width_diffs,omitempty"`
	Diffs        []CellDiff        `json:"diffs,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
	Summary      string            `json:"summary"`
	Evidence     *SnapshotEvidence `json:"evidence,omitempty"`
	expected     *Frame
	actual       *Frame
	masks        []SnapshotMask
}

// CompareFrames compares expected and actual cell grids for exact geometry,
// border glyphs, character text, wide-character placement/width, and SGR style.
// Only cells covered by a validated SnapshotMask are exempt from comparison.
func CompareFrames(expected, actual *Frame, masks []SnapshotMask) (SnapshotResult, error) {
	if expected == nil {
		return SnapshotResult{}, fmt.Errorf("%w: expected frame must not be nil", ErrInvalidArg)
	}
	if actual == nil {
		return SnapshotResult{}, fmt.Errorf("%w: actual frame must not be nil", ErrInvalidArg)
	}
	if err := ValidateMasks(masks, expected.Width(), expected.Height()); err != nil {
		return SnapshotResult{}, err
	}

	res := SnapshotResult{
		ExpectedW: expected.Width(),
		ExpectedH: expected.Height(),
		ActualW:   actual.Width(),
		ActualH:   actual.Height(),
		expected:  expected,
		actual:    actual,
		masks:     append([]SnapshotMask(nil), masks...),
	}

	if res.ExpectedW != res.ActualW || res.ExpectedH != res.ActualH {
		res.SizeMismatch = true
	}

	maxH := max(res.ExpectedH, res.ActualH)
	maxW := max(res.ExpectedW, res.ActualW)

	for row := range maxH {
		for col := range maxW {
			if isMasked(masks, col, row) {
				res.MaskedCells++
				continue
			}
			exp, expOK := expected.Cell(row, col)
			act, actOK := actual.Cell(row, col)
			kind, differs := diffCell(exp, expOK, act, actOK)
			if !differs {
				continue
			}
			res.TotalDiffs++
			switch kind {
			case DiffBorder:
				res.BorderDiffs++
			case DiffWidth:
				res.WidthDiffs++
			case DiffStyle:
				res.StyleDiffs++
			default:
				res.TextDiffs++
			}
			if len(res.Diffs) < MaxReportedCellDiffs {
				res.Diffs = append(res.Diffs, CellDiff{
					Row:      row,
					Col:      col,
					Kind:     kind,
					Expected: exp,
					Actual:   act,
				})
			} else {
				res.Truncated = true
			}
		}
	}

	res.Match = !res.SizeMismatch && res.TotalDiffs == 0
	res.Summary = buildSnapshotSummary(res)
	return res, nil
}

func diffCell(exp Cell, expOK bool, act Cell, actOK bool) (CellDiffKind, bool) {
	if expOK != actOK {
		if expOK && isBorderGlyph(exp.Text) {
			return DiffBorder, true
		}
		if actOK && isBorderGlyph(act.Text) {
			return DiffBorder, true
		}
		return DiffText, true
	}
	if !expOK {
		return "", false
	}
	// Check width / continuation mismatch first because it represents misplaced
	// or split wide characters even when plain text looks similar.
	if exp.Continuation != act.Continuation || exp.Width != act.Width {
		return DiffWidth, true
	}
	if exp.Text != act.Text {
		if isBorderGlyph(exp.Text) || isBorderGlyph(act.Text) {
			return DiffBorder, true
		}
		return DiffText, true
	}
	if exp.Style != act.Style {
		return DiffStyle, true
	}
	return "", false
}

func isBorderGlyph(text string) bool {
	switch text {
	case "╭", "╮", "╰", "╯", "┌", "┐", "└", "┘", "│", "─", "├", "┤", "┬", "┴", "┼":
		return true
	default:
		return false
	}
}

func buildSnapshotSummary(res SnapshotResult) string {
	if res.Match {
		if res.MaskedCells > 0 {
			return fmt.Sprintf("match (%dx%d, %d masked cell(s))", res.ExpectedW, res.ExpectedH, res.MaskedCells)
		}
		return fmt.Sprintf("match (%dx%d)", res.ExpectedW, res.ExpectedH)
	}
	var parts []string
	if res.SizeMismatch {
		parts = append(parts, fmt.Sprintf("size mismatch: expected %dx%d, got %dx%d",
			res.ExpectedW, res.ExpectedH, res.ActualW, res.ActualH))
	}
	if res.TotalDiffs > 0 {
		var breakdown []string
		if res.BorderDiffs > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d border", res.BorderDiffs))
		}
		if res.WidthDiffs > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d width/wide", res.WidthDiffs))
		}
		if res.TextDiffs > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d text", res.TextDiffs))
		}
		if res.StyleDiffs > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d style", res.StyleDiffs))
		}
		parts = append(parts, fmt.Sprintf("%d differing cell(s) (%s)", res.TotalDiffs, strings.Join(breakdown, ", ")))
	}
	if res.MaskedCells > 0 {
		parts = append(parts, fmt.Sprintf("%d masked cell(s)", res.MaskedCells))
	}
	return strings.Join(parts, "; ")
}

// ExtractRegionFrame locates spec within f and returns a standalone sub-frame
// covering the region's outer rectangle (including borders for dialogs/panes).
func ExtractRegionFrame(f *Frame, spec RegionSpec) (*Frame, ResolvedRegion, error) {
	if f == nil {
		return nil, ResolvedRegion{}, fmt.Errorf("%w: frame must not be nil", ErrInvalidArg)
	}
	region, err := LocateRegion(f, spec)
	if err != nil {
		return nil, ResolvedRegion{}, err
	}
	sub := CropFrame(f, region.Outer)
	return sub, region, nil
}

// CropFrame copies the cells inside rect into a new 0-based Frame.
func CropFrame(f *Frame, r Rect) *Frame {
	if f == nil || r.Empty() {
		return &Frame{}
	}
	y0 := max(0, r.Y)
	y1 := min(f.height, r.Bottom())
	x0 := max(0, r.X)
	x1 := min(f.width, r.Right())
	if y0 >= y1 || x0 >= x1 {
		return &Frame{}
	}
	h := y1 - y0
	w := x1 - x0
	rows := make([][]Cell, h)
	for ry := range h {
		src := f.rows[y0+ry]
		dst := make([]Cell, w)
		for rx := range w {
			c := src[x0+rx]
			c.Row = ry
			c.Col = rx
			dst[rx] = c
		}
		rows[ry] = dst
	}
	return &Frame{
		width:  w,
		height: h,
		rows:   rows,
	}
}

// RenderANSI serializes f back to an ANSI string preserving SGR colors,
// emphasis, wide characters, and exact column widths.
func RenderANSI(f *Frame) string {
	if f == nil || f.height == 0 {
		return ""
	}
	var b strings.Builder
	var cur Style
	for row := range f.height {
		if row > 0 {
			if !cur.IsDefault() {
				b.WriteString("\x1b[0m")
				cur = Style{}
			}
			b.WriteByte('\n')
		}
		cells := f.rows[row]
		for col := range f.width {
			c := cells[col]
			if c.Continuation {
				continue
			}
			if c.Style != cur {
				b.WriteString(encodeStyleSGR(c.Style))
				cur = c.Style
			}
			if c.Text == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(c.Text)
			}
		}
	}
	if !cur.IsDefault() {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func encodeStyleSGR(st Style) string {
	if st.IsDefault() {
		return "\x1b[0m"
	}
	params := []string{"0"}
	if st.Emphasis.Has(EmphasisBold) {
		params = append(params, "1")
	}
	if st.Emphasis.Has(EmphasisFaint) {
		params = append(params, "2")
	}
	if st.Emphasis.Has(EmphasisItalic) {
		params = append(params, "3")
	}
	if st.Emphasis.Has(EmphasisUnderline) {
		params = append(params, "4")
	}
	if st.Emphasis.Has(EmphasisBlink) {
		params = append(params, "5")
	}
	if st.Emphasis.Has(EmphasisReverse) {
		params = append(params, "7")
	}
	if st.Emphasis.Has(EmphasisStrikethrough) {
		params = append(params, "9")
	}
	params = append(params, colorToSGR(st.FG, false)...)
	params = append(params, colorToSGR(st.BG, true)...)
	return "\x1b[" + strings.Join(params, ";") + "m"
}

func colorToSGR(c Color, bg bool) []string {
	switch c.Kind {
	case ColorBasic:
		if c.Index < 8 {
			base := 30
			if bg {
				base = 40
			}
			return []string{fmt.Sprint(base + int(c.Index))}
		}
		base := 90
		if bg {
			base = 100
		}
		return []string{fmt.Sprint(base + int(c.Index-8))}
	case ColorIndexed:
		lead := "38"
		if bg {
			lead = "48"
		}
		return []string{lead, "5", fmt.Sprint(c.Index)}
	case ColorRGB:
		lead := "38"
		if bg {
			lead = "48"
		}
		return []string{lead, "2", fmt.Sprint(c.R), fmt.Sprint(c.G), fmt.Sprint(c.B)}
	default:
		return nil
	}
}

// FormatDiff renders a human-readable plain-text visual diff showing expected
// vs actual lines, a per-cell marker row (`B` border, `W` width/wide, `T` text,
// `S` style, `M` masked), and cell-level details.
func FormatDiff(res SnapshotResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Snapshot: %s\n", orDefault(res.Name, "<unnamed>"))
	fmt.Fprintf(&b, "Result:   %s\n", res.Summary)
	if len(res.masks) > 0 {
		fmt.Fprintln(&b, "Masks:")
		for _, m := range res.masks {
			fmt.Fprintf(&b, "  - %s: %s\n", m.Rect(), m.Reason)
		}
	}
	if res.Match {
		return b.String()
	}

	diffMap := make(map[[2]int]CellDiffKind, len(res.Diffs))
	if res.expected != nil && res.actual != nil {
		maxH := max(res.ExpectedH, res.ActualH)
		maxW := max(res.ExpectedW, res.ActualW)
		for row := range maxH {
			for col := range maxW {
				if isMasked(res.masks, col, row) {
					continue
				}
				exp, expOK := res.expected.Cell(row, col)
				act, actOK := res.actual.Cell(row, col)
				if kind, differs := diffCell(exp, expOK, act, actOK); differs {
					diffMap[[2]int{row, col}] = kind
				}
			}
		}
		fmt.Fprintln(&b)
		for row := range maxH {
			rowHasDiff := false
			for col := range maxW {
				if _, ok := diffMap[[2]int{row, col}]; ok {
					rowHasDiff = true
					break
				}
			}
			if !rowHasDiff {
				continue
			}
			fmt.Fprintf(&b, "Row %d:\n", row)
			fmt.Fprintf(&b, "  exp: %s\n", res.expected.RowText(row))
			fmt.Fprintf(&b, "  act: %s\n", res.actual.RowText(row))
			var markers strings.Builder
			for col := range maxW {
				switch {
				case isMasked(res.masks, col, row):
					markers.WriteByte('M')
				case diffMap[[2]int{row, col}] == DiffBorder:
					markers.WriteByte('B')
				case diffMap[[2]int{row, col}] == DiffWidth:
					markers.WriteByte('W')
				case diffMap[[2]int{row, col}] == DiffStyle:
					markers.WriteByte('S')
				case diffMap[[2]int{row, col}] == DiffText:
					markers.WriteByte('T')
				default:
					markers.WriteByte(' ')
				}
			}
			fmt.Fprintf(&b, "  dif: %s\n", strings.TrimRight(markers.String(), " "))
		}
	}

	if len(res.Diffs) > 0 {
		fmt.Fprintln(&b, "\nCell differences:")
		for _, d := range res.Diffs {
			fmt.Fprintf(&b, "  (%d,%d) [%s] exp=(%q w=%d cont=%t style=%s) act=(%q w=%d cont=%t style=%s)\n",
				d.Row, d.Col, d.Kind,
				d.Expected.Text, d.Expected.Width, d.Expected.Continuation, d.Expected.Style,
				d.Actual.Text, d.Actual.Width, d.Actual.Continuation, d.Actual.Style,
			)
		}
		if res.Truncated {
			fmt.Fprintf(&b, "  ... (%d total differing cell(s); showing first %d)\n", res.TotalDiffs, len(res.Diffs))
		}
	}
	return b.String()
}

// FormatDiffANSI renders an ANSI-highlighted visual diff frame where differing
// cells have a red background, style-only diffs have a magenta background, and
// masked dynamic cells are dimmed.
func FormatDiffANSI(res SnapshotResult) string {
	if res.expected == nil || res.actual == nil {
		return FormatDiff(res)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\x1b[1mSnapshot: %s\x1b[0m — %s\n", orDefault(res.Name, "<unnamed>"), res.Summary)
	maxH := max(res.ExpectedH, res.ActualH)
	maxW := max(res.ExpectedW, res.ActualW)
	for row := range maxH {
		for col := range maxW {
			exp, expOK := res.expected.Cell(row, col)
			act, actOK := res.actual.Cell(row, col)
			if actOK && act.Continuation {
				continue
			}
			glyph := " "
			if actOK && act.Text != "" {
				glyph = act.Text
			} else if expOK && exp.Text != "" && !exp.Continuation {
				glyph = exp.Text
			}
			if isMasked(res.masks, col, row) {
				b.WriteString("\x1b[2;33m")
				b.WriteString(glyph)
				b.WriteString("\x1b[0m")
				continue
			}
			kind, differs := diffCell(exp, expOK, act, actOK)
			if !differs {
				if actOK {
					b.WriteString(encodeStyleSGR(act.Style))
				}
				b.WriteString(glyph)
				if actOK && !act.Style.IsDefault() {
					b.WriteString("\x1b[0m")
				}
				continue
			}
			switch kind {
			case DiffStyle:
				b.WriteString("\x1b[45;97m") // magenta bg for style-only diff
			case DiffWidth:
				b.WriteString("\x1b[46;30m") // cyan bg for wide/alignment diff
			case DiffBorder:
				b.WriteString("\x1b[41;97;1m") // bold red bg for border diff
			default:
				b.WriteString("\x1b[41;97m") // red bg for text/size diff
			}
			b.WriteString(glyph)
			b.WriteString("\x1b[0m")
		}
		b.WriteByte('\n')
	}
	b.WriteString("\x1b[2mLegend: [red]=text/size [bold red]=border [magenta]=style [cyan]=width/wide [dim yellow]=masked\x1b[0m\n")
	return b.String()
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

package driver

import (
	"fmt"
	"image/color"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// ColorKind identifies how a terminal cell's foreground or background color is encoded.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorBasic             // ANSI 3/4-bit color 0..15 (SGR 30-37, 40-47, 90-97, 100-107)
	ColorIndexed           // ANSI 256-color palette index 0..255 (SGR 38;5;n / 48;5;n)
	ColorRGB               // 24-bit truecolor RGB (SGR 38;2;r;g;b / 48;2;r;g;b)
)

// Color is a comparable terminal color value.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

// RGBColor constructs a 24-bit truecolor Color.
func RGBColor(r, g, b uint8) Color {
	return Color{Kind: ColorRGB, R: r, G: g, B: b}
}

// BasicColor constructs an ANSI 0..15 basic Color.
func BasicColor(idx uint8) Color {
	return Color{Kind: ColorBasic, Index: idx}
}

// IndexedColor constructs an ANSI 256-color palette Color.
func IndexedColor(idx uint8) Color {
	return Color{Kind: ColorIndexed, Index: idx}
}

// ParseColor parses a color string such as "default", "#rrggbb", "ansi(N)", or "idx(N)".
func ParseColor(s string) (Color, error) {
	trimmed := strings.TrimSpace(strings.ToLower(s))
	switch {
	case trimmed == "" || trimmed == "default":
		return Color{}, nil
	case strings.HasPrefix(trimmed, "#") && len(trimmed) == 7:
		r, err1 := strconv.ParseUint(trimmed[1:3], 16, 8)
		g, err2 := strconv.ParseUint(trimmed[3:5], 16, 8)
		b, err3 := strconv.ParseUint(trimmed[5:7], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return Color{}, fmt.Errorf("%w: invalid hex color %q", ErrInvalidArg, s)
		}
		return RGBColor(uint8(r), uint8(g), uint8(b)), nil
	case strings.HasPrefix(trimmed, "ansi(") && strings.HasSuffix(trimmed, ")"):
		n, err := strconv.ParseUint(trimmed[5:len(trimmed)-1], 10, 8)
		if err != nil || n > 15 {
			return Color{}, fmt.Errorf("%w: invalid ansi color %q (want 0..15)", ErrInvalidArg, s)
		}
		return BasicColor(uint8(n)), nil
	case strings.HasPrefix(trimmed, "idx(") && strings.HasSuffix(trimmed, ")"):
		n, err := strconv.ParseUint(trimmed[4:len(trimmed)-1], 10, 8)
		if err != nil {
			return Color{}, fmt.Errorf("%w: invalid indexed color %q (want 0..255)", ErrInvalidArg, s)
		}
		return IndexedColor(uint8(n)), nil
	default:
		return Color{}, fmt.Errorf("%w: unsupported color %q (use #rrggbb, ansi(N), idx(N), or default)", ErrInvalidArg, s)
	}
}

// IsDefault reports whether c is the terminal default color.
func (c Color) IsDefault() bool {
	return c.Kind == ColorDefault
}

// String returns a concise human-readable representation of c.
func (c Color) String() string {
	switch c.Kind {
	case ColorBasic:
		return fmt.Sprintf("ansi(%d)", c.Index)
	case ColorIndexed:
		return fmt.Sprintf("idx(%d)", c.Index)
	case ColorRGB:
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	default:
		return "default"
	}
}

// Emphasis is a bitmask of SGR display attributes on a terminal cell.
type Emphasis uint16

const (
	EmphasisBold Emphasis = 1 << iota
	EmphasisFaint
	EmphasisItalic
	EmphasisUnderline
	EmphasisBlink
	EmphasisReverse
	EmphasisStrikethrough
)

// Has reports whether e contains all flags in mask.
func (e Emphasis) Has(mask Emphasis) bool {
	return e&mask == mask
}

// String returns a human-readable "+"-joined list of emphasis flags, or "none".
func (e Emphasis) String() string {
	if e == 0 {
		return "none"
	}
	var parts []string
	if e.Has(EmphasisBold) {
		parts = append(parts, "bold")
	}
	if e.Has(EmphasisFaint) {
		parts = append(parts, "faint")
	}
	if e.Has(EmphasisItalic) {
		parts = append(parts, "italic")
	}
	if e.Has(EmphasisUnderline) {
		parts = append(parts, "underline")
	}
	if e.Has(EmphasisBlink) {
		parts = append(parts, "blink")
	}
	if e.Has(EmphasisReverse) {
		parts = append(parts, "reverse")
	}
	if e.Has(EmphasisStrikethrough) {
		parts = append(parts, "strikethrough")
	}
	return strings.Join(parts, "+")
}

// Style captures the SGR foreground, background, and emphasis of a cell.
type Style struct {
	FG       Color
	BG       Color
	Emphasis Emphasis
}

// IsDefault reports whether s has default foreground, default background, and no emphasis.
func (s Style) IsDefault() bool {
	return s.FG.IsDefault() && s.BG.IsDefault() && s.Emphasis == 0
}

// String formats s concisely for assertion diagnostics.
func (s Style) String() string {
	if s.IsDefault() {
		return "default"
	}
	var parts []string
	if !s.FG.IsDefault() {
		parts = append(parts, "fg="+s.FG.String())
	}
	if !s.BG.IsDefault() {
		parts = append(parts, "bg="+s.BG.String())
	}
	if s.Emphasis != 0 {
		parts = append(parts, s.Emphasis.String())
	}
	return strings.Join(parts, " ")
}

// Cell is one display column in a parsed terminal Frame.
// Wide graphemes (Width > 1) occupy their starting column with Continuation == false
// and Width >= 2, followed by Width-1 continuation cells with Continuation == true
// and Width == 0.
type Cell struct {
	Row          int
	Col          int
	Text         string
	Width        int
	Continuation bool
	Style        Style
}

// Rect is a 0-based cell rectangle [X, X+W) x [Y, Y+H).
type Rect struct {
	X, Y, W, H int
}

// Right returns the exclusive right column X + W.
func (r Rect) Right() int { return r.X + r.W }

// Bottom returns the exclusive bottom row Y + H.
func (r Rect) Bottom() int { return r.Y + r.H }

// Empty reports whether r has zero area.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Contains reports whether (col, row) lies inside r.
func (r Rect) Contains(col, row int) bool {
	return !r.Empty() && col >= r.X && col < r.Right() && row >= r.Y && row < r.Bottom()
}

// ContainsRect reports whether other lies entirely inside r.
func (r Rect) ContainsRect(other Rect) bool {
	return !r.Empty() && !other.Empty() &&
		other.X >= r.X && other.Y >= r.Y &&
		other.Right() <= r.Right() && other.Bottom() <= r.Bottom()
}

// Intersects reports whether r and other overlap by at least one cell.
func (r Rect) Intersects(other Rect) bool {
	return !r.Empty() && !other.Empty() &&
		r.X < other.Right() && other.X < r.Right() &&
		r.Y < other.Bottom() && other.Y < r.Bottom()
}

// String formats r in compact coordinate notation.
func (r Rect) String() string {
	return fmt.Sprintf("(x=%d,y=%d,w=%d,h=%d)", r.X, r.Y, r.W, r.H)
}

// StyledSpan is a contiguous run of cells on one row sharing the same Style.
type StyledSpan struct {
	Row   int
	Col   int
	Width int
	Text  string
	Style Style
}

// Frame is a parsed 2D grid of terminal display cells derived from one ANSI capture.
// Both plain text and style queries read from this same parsed grid.
type Frame struct {
	width  int
	height int
	rows   [][]Cell
}

// ParseFrame parses an ANSI terminal capture (such as Session.ScreenANSI or a
// Bubble Tea / Lip Gloss render) into a 2D grid of display cells with 0-based
// coordinates, Unicode grapheme widths, combining marks, colors, and emphasis.
func ParseFrame(raw string) *Frame {
	if raw == "" {
		return &Frame{}
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	// Strip a single trailing newline (as emitted by tmux capture-pane) so an
	// N-row capture produces N rows rather than N+1.
	normalized = strings.TrimSuffix(normalized, "\n")
	lines := strings.Split(normalized, "\n")

	p := ansi.NewParser()
	p.SetParamsSize(32)
	p.SetDataSize(1024)

	var curStyle Style
	parsedRows := make([][]Cell, len(lines))
	maxW := 0

	for rowIdx, line := range lines {
		cells := parseLineCells(line, rowIdx, &curStyle, p)
		parsedRows[rowIdx] = cells
		if len(cells) > maxW {
			maxW = len(cells)
		}
	}

	// Pad shorter rows to a uniform rectangular grid using default-styled spaces.
	for rowIdx, row := range parsedRows {
		if len(row) < maxW {
			padded := make([]Cell, maxW)
			copy(padded, row)
			for col := len(row); col < maxW; col++ {
				padded[col] = Cell{
					Row:   rowIdx,
					Col:   col,
					Text:  " ",
					Width: 1,
				}
			}
			parsedRows[rowIdx] = padded
		}
	}

	return &Frame{
		width:  maxW,
		height: len(parsedRows),
		rows:   parsedRows,
	}
}

// parseLineCells parses one line of an ANSI capture into display cells.
// SGR 8 (conceal), 21, and 53 as well as cursor/erase CSI sequences other than
// C (such as H, K, and J) are ignored; this is safe for `tmux capture-pane -e`
// because tmux resolves cursor motion and erasures in its virtual screen first
// and emits pre-laid-out visible lines carrying only SGR styling.
func parseLineCells(line string, rowIdx int, curStyle *Style, p *ansi.Parser) []Cell {
	var row []Cell
	col := 0
	var state byte

	ensureCol := func(target int) {
		for len(row) < target {
			c := len(row)
			row = append(row, Cell{
				Row:   rowIdx,
				Col:   c,
				Text:  " ",
				Width: 1,
			})
		}
	}

	// clearWideOverlap repairs any wide-character pair broken when overwriting
	// an existing column (e.g. after a carriage return).
	clearWideOverlap := func(pos int) {
		if pos < 0 || pos >= len(row) {
			return
		}
		if row[pos].Continuation {
			for back := pos - 1; back >= 0; back-- {
				isLead := !row[back].Continuation
				row[back] = Cell{Row: rowIdx, Col: back, Text: " ", Width: 1, Style: row[back].Style}
				if isLead {
					break
				}
			}
			row[pos] = Cell{Row: rowIdx, Col: pos, Text: " ", Width: 1, Style: row[pos].Style}
		} else if row[pos].Width > 1 {
			for k := 1; k < row[pos].Width && pos+k < len(row); k++ {
				row[pos+k] = Cell{Row: rowIdx, Col: pos + k, Text: " ", Width: 1, Style: row[pos+k].Style}
			}
		}
	}

	writeCell := func(text string, width int, style Style) {
		ensureCol(col + width)
		for k := range width {
			clearWideOverlap(col + k)
		}
		row[col] = Cell{
			Row:   rowIdx,
			Col:   col,
			Text:  text,
			Width: width,
			Style: style,
		}
		for k := 1; k < width; k++ {
			row[col+k] = Cell{
				Row:          rowIdx,
				Col:          col + k,
				Text:         "",
				Width:        0,
				Continuation: true,
				Style:        style,
			}
		}
		col += width
	}

	rest := line
	for len(rest) > 0 {
		seq, width, n, newState := ansi.DecodeSequence(rest, state, p)
		state = newState
		rest = rest[n:]

		if width > 0 {
			writeCell(seq, width, *curStyle)
			continue
		}

		// Handle zero-width escape/control sequences and standalone combining marks.
		switch {
		case ansi.HasCsiPrefix(seq):
			cmd := ansi.Cmd(p.Command())
			if cmd.Prefix() == 0 && cmd.Intermediate() == 0 {
				switch cmd.Final() {
				case 'm':
					applySGR(curStyle, p.Params())
				case 'C':
					step, _, _ := p.Params().Param(0, 1)
					if step < 1 {
						step = 1
					}
					for range step {
						writeCell(" ", 1, *curStyle)
					}
				}
			}
		case ansi.HasEscPrefix(seq), ansi.HasOscPrefix(seq), ansi.HasDcsPrefix(seq),
			ansi.HasApcPrefix(seq), ansi.HasPmPrefix(seq), ansi.HasSosPrefix(seq):
			// Ignore non-SGR escape sequences (OSC hyperlinks, OSC 11, etc.).
		case seq == "\r":
			col = 0
		case seq == "\t":
			spaces := 8 - (col % 8)
			for range spaces {
				writeCell(" ", 1, *curStyle)
			}
		case len(seq) > 0 && isAttachableCombining(seq):
			// Attach a standalone combining mark or variation selector (for
			// example, one separated from its base rune by an SGR code) onto
			// the preceding non-continuation cell.
			for back := col - 1; back >= 0 && back < len(row); back-- {
				if !row[back].Continuation {
					row[back].Text += seq
					break
				}
			}
		}
	}

	return row
}

// expandMarginTabs expands horizontal tabs to 8-column stops while clamping at
// the terminal's right margin (cols-1), matching VT100/tmux cursor behavior.
// Without clamping, tmux capture-pane's trailing tab compression before a right
// box border pushes the border to column cols instead of cols-1.
func expandMarginTabs(raw string, cols int) string {
	if cols <= 0 || !strings.ContainsRune(raw, '\t') {
		return raw
	}
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		if !strings.ContainsRune(line, '\t') {
			continue
		}
		var out strings.Builder
		col := 0
		var state byte
		rest := line
		for len(rest) > 0 {
			seq, width, n, newState := ansi.DecodeSequence(rest, state, nil)
			state = newState
			rest = rest[n:]
			switch {
			case seq == "\t":
				next := col + (8 - (col % 8))
				if next >= cols {
					next = cols - 1
				}
				if next > col {
					out.WriteString(strings.Repeat(" ", next-col))
					col = next
				}
			case seq == "\r":
				out.WriteString(seq)
				col = 0
			default:
				out.WriteString(seq)
				if width > 0 {
					col += width
				}
			}
		}
		lines[i] = out.String()
	}
	return strings.Join(lines, "\n")
}

func isAttachableCombining(seq string) bool {
	r, _ := utf8.DecodeRuneInString(seq)
	if r == utf8.RuneError {
		return false
	}
	return unicode.Is(unicode.Mn, r) ||
		unicode.Is(unicode.Me, r) ||
		unicode.Is(unicode.Mc, r) ||
		r == '\u200d' ||
		(r >= 0xfe00 && r <= 0xfe0f)
}

func applySGR(st *Style, params ansi.Params) {
	if len(params) == 0 {
		*st = Style{}
		return
	}
	for i := 0; i < len(params); {
		p := params[i]
		code := p.Param(0)
		switch {
		case code == 0:
			*st = Style{}
			i++
		case code == 1:
			st.Emphasis |= EmphasisBold
			i++
		case code == 2:
			st.Emphasis |= EmphasisFaint
			i++
		case code == 3:
			st.Emphasis |= EmphasisItalic
			i++
		case code == 4:
			if p.HasMore() && i+1 < len(params) {
				sub := params[i+1].Param(0)
				if sub == 0 {
					st.Emphasis &^= EmphasisUnderline
				} else {
					st.Emphasis |= EmphasisUnderline
				}
				i += 2
				for i < len(params) && params[i-1].HasMore() {
					i++
				}
			} else {
				st.Emphasis |= EmphasisUnderline
				i++
			}
		case code == 5 || code == 6:
			st.Emphasis |= EmphasisBlink
			i++
		case code == 7:
			st.Emphasis |= EmphasisReverse
			i++
		case code == 9:
			st.Emphasis |= EmphasisStrikethrough
			i++
		case code == 22:
			st.Emphasis &^= EmphasisBold | EmphasisFaint
			i++
		case code == 23:
			st.Emphasis &^= EmphasisItalic
			i++
		case code == 24:
			st.Emphasis &^= EmphasisUnderline
			i++
		case code == 25:
			st.Emphasis &^= EmphasisBlink
			i++
		case code == 27:
			st.Emphasis &^= EmphasisReverse
			i++
		case code == 29:
			st.Emphasis &^= EmphasisStrikethrough
			i++
		case code >= 30 && code <= 37:
			st.FG = BasicColor(uint8(code - 30))
			i++
		case code == 38:
			var co color.Color
			if n := ansi.ReadStyleColor(params[i:], &co); n > 0 {
				if c, ok := colorFromStd(co); ok {
					st.FG = c
				}
				i += n
			} else {
				i++
			}
		case code == 39:
			st.FG = Color{}
			i++
		case code >= 40 && code <= 47:
			st.BG = BasicColor(uint8(code - 40))
			i++
		case code == 48:
			var co color.Color
			if n := ansi.ReadStyleColor(params[i:], &co); n > 0 {
				if c, ok := colorFromStd(co); ok {
					st.BG = c
				}
				i += n
			} else {
				i++
			}
		case code == 49:
			st.BG = Color{}
			i++
		case code == 58:
			var co color.Color
			if n := ansi.ReadStyleColor(params[i:], &co); n > 0 {
				i += n
			} else {
				i++
			}
		case code == 59:
			i++
		case code >= 90 && code <= 97:
			st.FG = BasicColor(uint8(code - 90 + 8))
			i++
		case code >= 100 && code <= 107:
			st.BG = BasicColor(uint8(code - 100 + 8))
			i++
		default:
			i++
		}
	}
}

func colorFromStd(c color.Color) (Color, bool) {
	if c == nil || c == color.Transparent {
		return Color{}, true
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return BasicColor(uint8(v)), true
	case ansi.IndexedColor:
		return IndexedColor(uint8(v)), true
	case ansi.RGBColor:
		return RGBColor(v.R, v.G, v.B), true
	case color.RGBA:
		return RGBColor(v.R, v.G, v.B), true
	default:
		r, g, b, _ := c.RGBA()
		return RGBColor(uint8(r>>8), uint8(g>>8), uint8(b>>8)), true
	}
}

// Width returns the number of display columns in f.
func (f *Frame) Width() int {
	if f == nil {
		return 0
	}
	return f.width
}

// Height returns the number of display rows in f.
func (f *Frame) Height() int {
	if f == nil {
		return 0
	}
	return f.height
}

// Bounds returns the full frame rectangle [0, Width) x [0, Height).
func (f *Frame) Bounds() Rect {
	if f == nil {
		return Rect{}
	}
	return Rect{X: 0, Y: 0, W: f.width, H: f.height}
}

// Cell returns the display cell at (row, col) and whether it is in bounds.
func (f *Frame) Cell(row, col int) (Cell, bool) {
	if f == nil || row < 0 || row >= f.height || col < 0 || col >= f.width {
		return Cell{}, false
	}
	return f.rows[row][col], true
}

// RowCells returns the slice of cells for row, or nil if row is out of bounds.
func (f *Frame) RowCells(row int) []Cell {
	if f == nil || row < 0 || row >= f.height {
		return nil
	}
	return f.rows[row]
}

// RowTextRange returns the plain text of columns [x0, x1) on row derived
// strictly from parsed display cells. Trailing spaces are preserved.
func (f *Frame) RowTextRange(row, x0, x1 int) string {
	text, _ := f.rowTextAndOffsets(row, x0, x1)
	return text
}

// RowText returns the right-trimmed plain text of row derived from parsed cells.
func (f *Frame) RowText(row int) string {
	return strings.TrimRight(f.RowTextRange(row, 0, f.Width()), " ")
}

// PlainText derives the complete plain-text screen from the parsed cell grid.
func (f *Frame) PlainText() string {
	if f == nil || f.height == 0 {
		return ""
	}
	lines := make([]string, f.height)
	for r := range f.height {
		lines[r] = f.RowText(r)
	}
	return strings.Join(lines, "\n")
}

// RectText derives right-trimmed plain text for each row inside r.
func (f *Frame) RectText(r Rect) string {
	if f == nil || r.Empty() {
		return ""
	}
	y0 := max(0, r.Y)
	y1 := min(f.height, r.Bottom())
	x0 := max(0, r.X)
	x1 := min(f.width, r.Right())
	if y0 >= y1 || x0 >= x1 {
		return ""
	}
	lines := make([]string, 0, y1-y0)
	for row := y0; row < y1; row++ {
		lines = append(lines, strings.TrimRight(f.RowTextRange(row, x0, x1), " "))
	}
	return strings.Join(lines, "\n")
}

// RowSpans returns contiguous runs of cells with identical Style in [x0, x1) on row.
func (f *Frame) RowSpans(row, x0, x1 int) []StyledSpan {
	if f == nil || row < 0 || row >= f.height {
		return nil
	}
	x0 = max(0, x0)
	x1 = min(f.width, x1)
	if x0 >= x1 {
		return nil
	}
	var spans []StyledSpan
	cells := f.rows[row]
	for col := x0; col < x1; col++ {
		c := cells[col]
		if c.Continuation {
			if len(spans) > 0 && spans[len(spans)-1].Style == c.Style {
				spans[len(spans)-1].Width++
			}
			continue
		}
		if len(spans) > 0 && spans[len(spans)-1].Style == c.Style {
			spans[len(spans)-1].Text += c.Text
			spans[len(spans)-1].Width++
		} else {
			spans = append(spans, StyledSpan{
				Row:   row,
				Col:   col,
				Width: 1,
				Text:  c.Text,
				Style: c.Style,
			})
		}
	}
	return spans
}

// HasSplitWide reports whether a wide grapheme is split across the left (x0)
// or right (x1) column boundary on row, returning the offending column.
func (f *Frame) HasSplitWide(row, x0, x1 int) (int, bool) {
	if f == nil || row < 0 || row >= f.height {
		return 0, false
	}
	x0 = max(0, x0)
	x1 = min(f.width, x1)
	if x0 >= x1 {
		return 0, false
	}
	if f.rows[row][x0].Continuation {
		return x0, true
	}
	for col := x0; col < x1; col++ {
		c := f.rows[row][col]
		if !c.Continuation && c.Width > 1 && col+c.Width > x1 {
			return col, true
		}
	}
	return 0, false
}

// cellOffset maps a byte span in rowTextAndOffsets back to its cell column and width.
type cellOffset struct {
	byteStart int
	byteEnd   int
	col       int
	width     int
}

func (f *Frame) rowTextAndOffsets(row, x0, x1 int) (string, []cellOffset) {
	if f == nil || row < 0 || row >= f.height {
		return "", nil
	}
	x0 = max(0, x0)
	x1 = min(f.width, x1)
	if x0 >= x1 {
		return "", nil
	}
	cells := f.rows[row]
	var b strings.Builder
	offsets := make([]cellOffset, 0, x1-x0)
	for col := x0; col < x1; col++ {
		c := cells[col]
		if c.Continuation {
			continue
		}
		start := b.Len()
		b.WriteString(c.Text)
		w := c.Width
		if col+w > x1 {
			w = x1 - col
		}
		offsets = append(offsets, cellOffset{
			byteStart: start,
			byteEnd:   b.Len(),
			col:       col,
			width:     w,
		})
	}
	return b.String(), offsets
}

// MatchTextInRow finds the first occurrence of sub within columns [x0, x1) on row
// and returns its exact display column and cell width (accounting for wide
// characters and combining marks).
func (f *Frame) MatchTextInRow(row, x0, x1 int, sub string) (col, width int, ok bool) {
	if sub == "" {
		return 0, 0, false
	}
	text, offsets := f.rowTextAndOffsets(row, x0, x1)
	idx := strings.Index(text, sub)
	if idx < 0 {
		return 0, 0, false
	}
	return byteSpanToCols(offsets, idx, idx+len(sub))
}

// MatchRegexInRow finds the first match of re within columns [x0, x1) on row
// and returns its exact display column, cell width, and matched text.
func (f *Frame) MatchRegexInRow(row, x0, x1 int, re *regexp.Regexp) (col, width int, match string, ok bool) {
	if re == nil {
		return 0, 0, "", false
	}
	text, offsets := f.rowTextAndOffsets(row, x0, x1)
	loc := re.FindStringIndex(text)
	if loc == nil {
		return 0, 0, "", false
	}
	col, width, ok = byteSpanToCols(offsets, loc[0], loc[1])
	if !ok {
		return 0, 0, "", false
	}
	return col, width, text[loc[0]:loc[1]], true
}

func byteSpanToCols(offsets []cellOffset, byteStart, byteEnd int) (col, width int, ok bool) {
	if byteStart == byteEnd {
		// Zero-length match: anchor at the cell covering byteStart.
		for _, off := range offsets {
			if byteStart >= off.byteStart && byteStart <= off.byteEnd {
				return off.col, 0, true
			}
		}
		return 0, 0, false
	}
	startCol, endCol := -1, -1
	for _, off := range offsets {
		if off.byteEnd <= byteStart {
			continue
		}
		if off.byteStart >= byteEnd {
			break
		}
		if startCol < 0 {
			startCol = off.col
		}
		endCol = off.col + off.width
	}
	if startCol < 0 || endCol < startCol {
		return 0, 0, false
	}
	return startCol, endCol - startCol, true
}

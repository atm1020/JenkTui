package driver

import (
	"regexp"
	"strings"
	"testing"
)

func TestParseFrameCoordinatesAndPlainText(t *testing.T) {
	t.Parallel()

	raw := "\x1b[1;38;2;137;180;250;48;2;49;50;68mHello\x1b[0m World\nLine 2\n"
	f := ParseFrame(raw)

	if f.Width() != 11 || f.Height() != 2 {
		t.Fatalf("size = %dx%d, want 11x2", f.Width(), f.Height())
	}
	if got, want := f.PlainText(), "Hello World\nLine 2"; got != want {
		t.Errorf("PlainText() = %q, want %q", got, want)
	}

	c0, ok := f.Cell(0, 0)
	if !ok {
		t.Fatal("Cell(0,0) missing")
	}
	wantStyle := Style{
		FG:       RGBColor(137, 180, 250),
		BG:       RGBColor(49, 50, 68),
		Emphasis: EmphasisBold,
	}
	if c0.Row != 0 || c0.Col != 0 || c0.Text != "H" || c0.Width != 1 || c0.Continuation || c0.Style != wantStyle {
		t.Errorf("Cell(0,0) = %+v, want H with %+v", c0, wantStyle)
	}

	// After reset, "World" must have default style.
	c6, ok := f.Cell(0, 6)
	if !ok || c6.Text != "W" || !c6.Style.IsDefault() {
		t.Errorf("Cell(0,6) = %+v, want default-styled W", c6)
	}

	// Shorter second line must be padded to Frame.Width with default spaces.
	cPad, ok := f.Cell(1, 10)
	if !ok || cPad.Row != 1 || cPad.Col != 10 || cPad.Text != " " || !cPad.Style.IsDefault() {
		t.Errorf("Cell(1,10) = %+v, want padded default space", cPad)
	}
}

func TestParseFrameSGRColorsAndEmphasis(t *testing.T) {
	t.Parallel()

	raw := "\x1b[31;42;3;4;7;9mA\x1b[23;24;27;29;91;104mB\x1b[38;5;208;48:2::10:20:30;2mC\x1b[22;39;49mD\x1b[4:3mE\x1b[4:0mF"
	f := ParseFrame(raw)
	if got := f.PlainText(); got != "ABCDEF" {
		t.Fatalf("PlainText() = %q, want ABCDEF", got)
	}

	tests := []struct {
		col  int
		text string
		want Style
	}{
		{
			col: 0, text: "A",
			want: Style{
				FG:       BasicColor(1),
				BG:       BasicColor(2),
				Emphasis: EmphasisItalic | EmphasisUnderline | EmphasisReverse | EmphasisStrikethrough,
			},
		},
		{
			col: 1, text: "B",
			want: Style{
				FG: BasicColor(9),
				BG: BasicColor(12),
			},
		},
		{
			col: 2, text: "C",
			want: Style{
				FG:       IndexedColor(208),
				BG:       RGBColor(10, 20, 30),
				Emphasis: EmphasisFaint,
			},
		},
		{
			col: 3, text: "D",
			want: Style{},
		},
		{
			col: 4, text: "E",
			want: Style{Emphasis: EmphasisUnderline},
		},
		{
			col: 5, text: "F",
			want: Style{},
		},
	}

	for _, tt := range tests {
		c, ok := f.Cell(0, tt.col)
		if !ok {
			t.Fatalf("Cell(0,%d) missing", tt.col)
		}
		if c.Text != tt.text || c.Style != tt.want {
			t.Errorf("Cell(0,%d) = %q %s, want %q %s", tt.col, c.Text, c.Style, tt.text, tt.want)
		}
	}
}

func TestParseFrameWideCharsAndCombiningMarks(t *testing.T) {
	t.Parallel()

	// "A" (col 0, w=1), "中" (col 1..2, w=2), "e\u0301" (col 3, w=1), "🚀" (col 4..5, w=2), "Z" (col 6, w=1)
	raw := "A\x1b[33m中\x1b[0me\u0301🚀Z"
	f := ParseFrame(raw)

	if f.Width() != 7 {
		t.Fatalf("Width() = %d, want 7 (row=%+v)", f.Width(), f.RowCells(0))
	}
	if got, want := f.PlainText(), "A中e\u0301🚀Z"; got != want {
		t.Errorf("PlainText() = %q, want %q", got, want)
	}

	// Verify lead and continuation cells for wide CJK character "中".
	lead, _ := f.Cell(0, 1)
	cont, _ := f.Cell(0, 2)
	if lead.Text != "中" || lead.Width != 2 || lead.Continuation || lead.Style.FG != BasicColor(3) {
		t.Errorf("lead cell = %+v", lead)
	}
	if cont.Text != "" || cont.Width != 0 || !cont.Continuation || cont.Style.FG != BasicColor(3) {
		t.Errorf("continuation cell = %+v", cont)
	}

	// Verify combining acute accent stays attached to "e" in column 3.
	comb, _ := f.Cell(0, 3)
	if comb.Text != "e\u0301" || comb.Width != 1 || comb.Continuation {
		t.Errorf("combining cell = %+v, want e+combining width 1", comb)
	}

	// Verify wide emoji occupies columns 4..5 and "Z" lands at column 6.
	emoji, _ := f.Cell(0, 4)
	emojiCont, _ := f.Cell(0, 5)
	zCell, _ := f.Cell(0, 6)
	if emoji.Text != "🚀" || emoji.Width != 2 || !emojiCont.Continuation || zCell.Text != "Z" || zCell.Col != 6 {
		t.Errorf("emoji=%+v cont=%+v z=%+v", emoji, emojiCont, zCell)
	}

	// Exact cell-column matching across wide chars and combining marks.
	col, w, ok := f.MatchTextInRow(0, 0, f.Width(), "Z")
	if !ok || col != 6 || w != 1 {
		t.Errorf("MatchTextInRow(Z) = (%d, %d, %v), want (6, 1, true)", col, w, ok)
	}
	col, w, ok = f.MatchTextInRow(0, 0, f.Width(), "中e\u0301")
	if !ok || col != 1 || w != 3 {
		t.Errorf("MatchTextInRow(中é) = (%d, %d, %v), want (1, 3, true)", col, w, ok)
	}
	col, w, match, ok := f.MatchRegexInRow(0, 0, f.Width(), regexp.MustCompile(`🚀Z`))
	if !ok || col != 4 || w != 3 || match != "🚀Z" {
		t.Errorf("MatchRegexInRow(🚀Z) = (%d, %d, %q, %v), want (4, 3, 🚀Z, true)", col, w, match, ok)
	}

	// Split wide character detection at slice boundaries.
	if splitCol, split := f.HasSplitWide(0, 2, 7); !split || splitCol != 2 {
		t.Errorf("HasSplitWide(2,7) = (%d, %v), want (2, true)", splitCol, split)
	}
	if splitCol, split := f.HasSplitWide(0, 0, 5); !split || splitCol != 4 {
		t.Errorf("HasSplitWide(0,5) = (%d, %v), want (4, true)", splitCol, split)
	}
	if _, split := f.HasSplitWide(0, 1, 6); split {
		t.Error("HasSplitWide(1,6) unexpectedly reported split")
	}
}

func TestParseFrameCombiningAcrossEscapeAndOSC(t *testing.T) {
	t.Parallel()

	// Combining accent separated by an SGR escape, plus an OSC 8 hyperlink that
	// must not leak into plain text or columns.
	raw := "\x1b]8;;https://example.com\x07e\x1b[31m\u0301\x1b]8;;\x07!"
	f := ParseFrame(raw)
	if f.Width() != 2 {
		t.Fatalf("Width() = %d, want 2", f.Width())
	}
	if got := f.PlainText(); got != "e\u0301!" {
		t.Errorf("PlainText() = %q, want %q", got, "e\u0301!")
	}
	c0, _ := f.Cell(0, 0)
	if c0.Text != "e\u0301" || c0.Width != 1 {
		t.Errorf("Cell(0,0) = %+v", c0)
	}
}

func TestParseFrameRowSpansAndRectText(t *testing.T) {
	t.Parallel()

	raw := "\x1b[32mOK\x1b[0m \x1b[1;44mSEL\x1b[0m\nsecond"
	f := ParseFrame(raw)

	spans := f.RowSpans(0, 0, f.Width())
	if len(spans) != 3 {
		t.Fatalf("len(spans) = %d (%+v), want 3", len(spans), spans)
	}
	if spans[0].Text != "OK" || spans[0].Col != 0 || spans[0].Width != 2 || spans[0].Style.FG != BasicColor(2) {
		t.Errorf("span[0] = %+v", spans[0])
	}
	if spans[1].Text != " " || spans[1].Col != 2 || !spans[1].Style.IsDefault() {
		t.Errorf("span[1] = %+v", spans[1])
	}
	if spans[2].Text != "SEL" || spans[2].Col != 3 || spans[2].Width != 3 || spans[2].Style.BG != BasicColor(4) || !spans[2].Style.Emphasis.Has(EmphasisBold) {
		t.Errorf("span[2] = %+v", spans[2])
	}

	if got := f.RectText(Rect{X: 3, Y: 0, W: 3, H: 2}); got != "SEL\nond" {
		t.Errorf("RectText = %q, want %q", got, "SEL\nond")
	}
}

func TestParseColor(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]Color{
		"default":  {},
		"#1e1e2e":  RGBColor(0x1e, 0x1e, 0x2e),
		"#AABBCC":  RGBColor(0xaa, 0xbb, 0xcc),
		"ansi(7)":  BasicColor(7),
		"idx(236)": IndexedColor(236),
	} {
		got, err := ParseColor(input)
		if err != nil || got != want {
			t.Errorf("ParseColor(%q) = (%v, %v), want (%v, nil)", input, got, err, want)
		}
	}
	for _, bad := range []string{"#fff", "#zzzzzz", "ansi(16)", "idx(999)", "blue"} {
		if _, err := ParseColor(bad); err == nil {
			t.Errorf("ParseColor(%q) succeeded, want error", bad)
		}
	}
}

func TestExpandMarginTabs(t *testing.T) {
	t.Parallel()

	// Mimic a 160-column My Runs row where tmux compresses trailing spaces
	// from column 143..158 into three tabs before the right border at col 159.
	line := "│" + strings.Repeat("x", 142) + "\x1b[39m\t\t\t\x1b[49m│"
	got := expandMarginTabs(line, 160)
	f := ParseFrame(got)
	if f.Width() != 160 {
		t.Fatalf("got frame width %d, want 160", f.Width())
	}
	if last, ok := f.Cell(0, 159); !ok || last.Text != "│" {
		t.Fatalf("got col 159 %q (ok=%t), want %q", last.Text, ok, "│")
	}
	// Normal non-margin tabs still expand to 8-column stops.
	if got := expandMarginTabs("ab\tc", 80); got != "ab      c" {
		t.Fatalf("got %q, want %q", got, "ab      c")
	}
}

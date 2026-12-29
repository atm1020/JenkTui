package table

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// padInputs covers plain, styled, wide, and over-long content, including a
// wide rune that straddles the cut.
func padInputs() []string {
	styled := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#ff8800"))
	return []string{
		"",
		"abc",
		"exactly-10",
		"much longer than any of the widths",
		styled.Render("styled"),
		styled.Render("a long styled value that is cut"),
		"界面",
		"a界面界面界面界面",
		styled.Render("界面界面界面界面") + "tail",
	}
}

func testRow(selected bool) Row {
	t := styles.GetTheme()
	base := t.S().Base
	if selected {
		base = base.Background(t.SelectedBackground)
	}
	return Row{Selected: selected, Base: base}
}

// oldPad is the padding every row used before Row.Pad: always rendered
// through the base style.
func oldPad(s string, width int, r Row) string {
	if n := width - ansi.StringWidth(s); n > 0 {
		s += r.Base.Render(strings.Repeat(" ", n))
	}
	return s
}

// assertSameOutput requires identical bytes on a selected row. On other rows
// only the styling of blank padding may differ, which is invisible.
func assertSameOutput(t *testing.T, selected bool, got, want string) {
	t.Helper()
	if selected && got != want {
		t.Fatalf("selected:\n got %q\nwant %q", got, want)
	}
	if ansi.Strip(got) != ansi.Strip(want) {
		t.Fatalf("text:\n got %q\nwant %q", ansi.Strip(got), ansi.Strip(want))
	}
}

func TestCellAndFitLineMatchStyledPadding(t *testing.T) {
	for _, selected := range []bool{false, true} {
		r := testRow(selected)
		for _, s := range padInputs() {
			for _, width := range []int{1, 2, 5, 10, 11, 24} {
				cut := s
				if ansi.StringWidth(cut) > width-1 {
					cut = ansi.Truncate(cut, width-1, "…")
				}
				assertSameOutput(t, selected, r.Cell(s, width), oldPad(cut, width, r))

				line := s
				if ansi.StringWidth(line) > width {
					line = ansi.Truncate(line, width, "")
				}
				got := fitLine(s, width, r)
				assertSameOutput(t, selected, got, oldPad(line, width, r))
				if w := ansi.StringWidth(got); w != width {
					t.Fatalf("fitLine(%q, %d) is %d cells", s, width, w)
				}
			}
		}
		if r.Cell("x", 0) != "" {
			t.Fatal("a hidden column rendered")
		}
	}
}

func TestPaddingIsPlainUnlessSelected(t *testing.T) {
	r := testRow(false)
	if got := r.Pad(3); got != "   " {
		t.Fatalf("Pad = %q", got)
	}
	if got := r.Pointer(); got != "  " {
		t.Fatalf("Pointer = %q", got)
	}
}

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func TestSelectedRowBackgroundSpansTheFrame(t *testing.T) {
	const width = 40
	m := newTable(3)
	line := strings.Split(m.View(block.FrameOpts{Title: "items"}), "\n")[3]
	if !strings.Contains(line, "job-0") {
		t.Fatalf("not the selected row: %q", line)
	}
	buf := uv.NewScreenBuffer(width, 1)
	uv.NewStyledString(line).Draw(buf, buf.Bounds())
	for x := range width {
		got := buf.CellAt(x, 0).Style.Bg
		if inner := x > 0 && x < width-1; inner != sameColor(got, styles.GetTheme().SelectedBackground) {
			t.Fatalf("column %d background %v", x, got)
		}
	}
}

// TestCachedFrameChromeFollowsItsInputs compares a table that has already
// drawn its frame with one drawing it for the first time.
func TestCachedFrameChromeFollowsItsInputs(t *testing.T) {
	themeType := styles.GetCurrentThemeType()
	t.Cleanup(func() {
		styles.SwitchTheme(themeType)
		styles.SetFocusDimmed(false)
	})

	nextTheme := styles.Nord
	if themeType == styles.Nord {
		nextTheme = styles.Github
	}

	opts := block.FrameOpts{Title: "items", Active: true}
	width, height, cursor := 40, 10, 0
	cached := newTable(20)
	before := cached.View(opts)

	for _, step := range []struct {
		name   string
		change func()
	}{
		{"cursor", func() { cursor = 7 }},
		{"resize", func() { width, height = 30, 8 }},
		{"title", func() { opts.Title, opts.Right = "branches", "20 items" }},
		{"focus", func() { opts.Active = false }},
		{"active again", func() { opts.Active = true }},
		{"dialog dims focus", func() { styles.SetFocusDimmed(true) }},
		{"theme", func() { styles.SwitchTheme(nextTheme) }},
	} {
		step.change()
		cached.SetSize(width, height)
		cached.SelectIndex(cursor)
		fresh := newTable(20)
		fresh.SetSize(width, height)
		fresh.SelectIndex(cursor)

		got := cached.View(opts)
		if want := fresh.View(opts); got != want {
			t.Fatalf("%s: stale frame:\n%s\nwant:\n%s", step.name, got, want)
		}
		if got == before {
			t.Fatalf("%s: frame did not change", step.name)
		}
		before = got
	}
}

func TestMemoizedRowsAreReusedBoundedAndDropped(t *testing.T) {
	themeType := styles.GetCurrentThemeType()
	t.Cleanup(func() { styles.SwitchTheme(themeType) })

	draws := 0
	m := New(Spec[item]{
		ID:      func(i item) string { return i.id },
		Row:     func(i item, r Row) string { draws++; return r.Pointer() + i.name },
		Memoize: true,
	}, newTable(0).keys)
	m.SetSize(40, 10)
	items := make([]item, 1000)
	for i := range items {
		items[i] = item{id: fmt.Sprint(i), name: fmt.Sprintf("job-%d", i)}
	}
	m.SetItems(items)
	view := func() int {
		draws = 0
		m.View(block.FrameOpts{})
		return draws
	}

	visible := view()
	if got := view(); got != 0 {
		t.Fatalf("unchanged view drew %d rows", got)
	}
	press(m, "j")
	if got := view(); got != 2 {
		t.Fatalf("cursor move drew %d rows, want the two that changed selection", got)
	}
	nextTheme := styles.Nord
	if themeType == styles.Nord {
		nextTheme = styles.Github
	}
	for _, step := range []struct {
		name   string
		change func()
	}{
		{"items", func() { m.SetItems(items) }},
		{"width", func() { m.SetSize(30, 10) }},
		{"theme", func() { styles.SwitchTheme(nextTheme) }},
	} {
		step.change()
		if got := view(); got != visible {
			t.Fatalf("%s: drew %d rows, want all %d", step.name, got, visible)
		}
	}
	for range items {
		press(m, "j")
		view()
		if limit := rowCacheScreens * m.visibleRows(); len(m.rows) > limit {
			t.Fatalf("%d rows memoized, limit %d", len(m.rows), limit)
		}
	}
}

func TestMemoizedRowsFollowTheirVariant(t *testing.T) {
	frame, draws := "a", 0
	m := New(Spec[item]{
		ID:      func(i item) string { return i.id },
		Row:     func(i item, r Row) string { draws++; return r.Pointer() + i.name },
		Memoize: true,
		RowVariant: func(i item) string {
			if i.id == "1" {
				return frame
			}
			return ""
		},
	}, newTable(0).keys)
	m.SetSize(40, 10)
	m.SetItems([]item{{"0", "static"}, {"1", "live"}, {"2", "static"}})
	for i, want := range []int{3, 1, 0} {
		draws = 0
		frame = []string{"a", "b", "a"}[i]
		m.View(block.FrameOpts{})
		if draws != want {
			t.Fatalf("frame %q: drew %d rows, want %d", frame, draws, want)
		}
	}
}

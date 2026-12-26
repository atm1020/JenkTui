package dialogshell

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestRenderExactLineWidthsAndRoundedChrome(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	for _, width := range []int{4, 12, 24, 40, 64, 100} {
		view := Render(Options{
			Title:       "Confirm Action",
			Note:        "safety",
			Subtitle:    "modal",
			BottomRight: "1/3",
			Width:       width,
			FooterHints: []Hint{
				{Key: "enter", Desc: "confirm"},
				{Key: "esc", Desc: "cancel"},
			},
		},
			Section{Body: "First section line\nSecond line"},
			Section{Body: "Full-width row", FullWidth: true},
		)

		lines := strings.Split(view, "\n")
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != width {
				t.Errorf("width %d line %d: cell width = %d, want %d\nline=%q", width, i, got, width, ansi.Strip(line))
			}
		}
		top := ansi.Strip(lines[0])
		bot := ansi.Strip(lines[len(lines)-1])
		if !strings.HasPrefix(top, "╭") || !strings.HasSuffix(top, "╮") {
			t.Errorf("width %d: top border missing rounded corners: %q", width, top)
		}
		if !strings.HasPrefix(bot, "╰") || !strings.HasSuffix(bot, "╯") {
			t.Errorf("width %d: bottom border missing rounded corners: %q", width, bot)
		}
		if width >= 40 {
			if !strings.Contains(top, "Confirm Action") || !strings.Contains(top, "modal") {
				t.Errorf("width %d: top border missing title/subtitle: %q", width, top)
			}
			if !strings.Contains(bot, "1/3") {
				t.Errorf("width %d: bottom border missing readout: %q", width, bot)
			}
		}
	}
}

func TestTopBorderPrioritizesTitleOverSubtitleOnTightWidth(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	view := Render(Options{
		Title:    "Could not load build details",
		Subtitle: "error",
		Width:    40,
	}, Section{Body: "details"})

	top := ansi.Strip(strings.Split(view, "\n")[0])
	if got := ansi.StringWidth(top); got != 40 {
		t.Fatalf("top width = %d, want 40 (%q)", got, top)
	}
	if !strings.Contains(top, "Could not load build details") {
		t.Fatalf("long title was truncated to make room for subtitle: %q", top)
	}
}

func TestRenderSectionDividersAndOmitDivider(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	view := Render(Options{
		Title: "Dialog",
		Width: 44,
	},
		Section{Body: "Section A"},
		Section{Body: "Section B"},
		Section{Body: "Section C", OmitDivider: true},
	)

	plain := ansi.Strip(view)
	rule := "│" + strings.Repeat("─", 42) + "│"
	if got := strings.Count(plain, rule); got != 1 {
		t.Fatalf("divider count = %d, want 1 (between A and B only):\n%s", got, plain)
	}
}

func TestRenderHeightClampingPreservesFooterHints(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	var bodyLines []string
	for i := range 20 {
		bodyLines = append(bodyLines, fmt.Sprintf("error detail line %d", i+1))
	}

	view := Render(Options{
		Title:        "Error",
		Width:        50,
		WindowHeight: 12, // MaxOverlayHeight = 9 -> 7 inner rows (5 body + divider + footer)
		FooterHints:  []Hint{{Key: "esc", Desc: "close"}, {Key: "y", Desc: "copy HTML"}},
	}, Section{Body: strings.Join(bodyLines, "\n")})

	lines := strings.Split(ansi.Strip(view), "\n")
	if got := len(lines); got != MaxOverlayHeight(12) {
		t.Fatalf("clamped height = %d, want %d:\n%s", got, MaxOverlayHeight(12), strings.Join(lines, "\n"))
	}
	footerRow := lines[len(lines)-2]
	if !strings.Contains(footerRow, "esc close") || !strings.Contains(footerRow, "y copy HTML") {
		t.Fatalf("footer hint row was lost during height clamping: %q\nfull:\n%s", footerRow, strings.Join(lines, "\n"))
	}
	plain := strings.Join(lines, "\n")
	if !strings.Contains(plain, "more lines)") {
		t.Fatalf("clamped body must display an explicit overflow indicator:\n%s", plain)
	}
}

func TestPinnedSectionsSurviveOverflowOfUnpinnedBody(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	var bodyLines []string
	for i := range 15 {
		bodyLines = append(bodyLines, fmt.Sprintf("detail line %d", i+1))
	}

	view := Render(Options{
		Title:        "Error",
		Width:        56,
		WindowHeight: 13, // MaxOverlayHeight = 10 -> 8 inner rows
		FooterHints:  []Hint{{Key: "esc", Desc: "close"}, {Key: "y", Desc: "copy HTML"}},
	},
		Section{Body: "\n" + strings.Join(bodyLines, "\n") + "\n"},
		Section{Body: "HTML may contain sensitive data.\nResponse is truncated.", Pinned: true},
	)

	plain := ansi.Strip(view)
	lines := strings.Split(plain, "\n")
	if len(lines) != MaxOverlayHeight(13) {
		t.Fatalf("height = %d, want %d:\n%s", len(lines), MaxOverlayHeight(13), plain)
	}
	if !strings.Contains(plain, "HTML may contain sensitive data.") || !strings.Contains(plain, "Response is truncated.") {
		t.Fatalf("pinned warning section was truncated:\n%s", plain)
	}
	if !strings.Contains(plain, "y copy HTML") {
		t.Fatalf("footer hints were lost when pinned warning fit:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines)") {
		t.Fatalf("truncated unpinned body missing overflow indicator:\n%s", plain)
	}
}

func TestPinnedSectionTakesPrecedenceOverFooterOnTinyTerminal(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	view := Render(Options{
		Title:        "Error",
		Width:        56,
		WindowHeight: 7, // MaxOverlayHeight = 4 -> 2 inner rows
		FooterHints:  []Hint{{Key: "esc", Desc: "close"}, {Key: "y", Desc: "copy HTML"}},
	},
		Section{Body: "long error\nline 2\nline 3"},
		Section{Body: "HTML may contain sensitive data.\nResponse is truncated.", Pinned: true},
	)

	plain := ansi.Strip(view)
	if !strings.Contains(plain, "HTML may contain sensitive data.") {
		t.Fatalf("pinned warning must be preserved on tiny terminal:\n%s", plain)
	}
	if strings.Contains(plain, "y copy HTML") {
		t.Fatalf("footer copy action must not displace pinned warning on tiny terminal:\n%s", plain)
	}
}

func TestRenderFixedHeightPadsToExactHeight(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	view := Render(Options{
		Title:       "Fixed",
		Width:       44,
		Height:      10,
		FooterHints: []Hint{{Key: "esc", Desc: "close"}},
	}, Section{Body: "one line"})

	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) != 10 {
		t.Fatalf("fixed height = %d, want 10:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[len(lines)-2], "esc close") {
		t.Fatalf("footer should stay pinned to bottom of fixed-height dialog:\n%s", strings.Join(lines, "\n"))
	}
}

func TestOpaqueDialogSurfaceRestoresBackgroundAfterResets(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	theme := styles.GetTheme()
	prevDialogBg := theme.DialogBackground
	theme.DialogBackground = color.RGBA{R: 25, G: 29, B: 36, A: 255}
	t.Cleanup(func() {
		theme.DialogBackground = prevDialogBg
		styles.SwitchTheme(prevTheme)
	})
	bgCode := strings.TrimPrefix(sgrBg(theme.DialogBackground), "\x1b[")

	pill := lipgloss.NewStyle().
		Foreground(theme.HighlightForeground).
		Background(theme.Primary).
		Render("Yes")
	accentText := lipgloss.NewStyle().
		Foreground(theme.Error).
		Render("Failure")

	view := Render(Options{
		Title:       "Opaque",
		Subtitle:    "check",
		Width:       48,
		FooterHints: []Hint{{Key: "esc", Desc: "close"}},
	}, Section{Body: accentText + " details\n" + pill + "  plain"})

	for i, line := range strings.Split(view, "\n") {
		if !strings.Contains(line, bgCode) {
			t.Errorf("line %d does not paint DialogBackground %q: %q", i, bgCode, line)
		}
	}

	// Specifically verify that after the pill resets with \x1b[m, the dialog
	// surface background is immediately restored before the gap and trailing text.
	surfaceSeq := sgrSurface(theme.FgBase, theme.DialogBackground)
	if !strings.Contains(view, "\x1b[m"+surfaceSeq+"  plain") {
		t.Fatalf("gap after styled pill did not restore dialog surface background:\n%q", view)
	}
}

func TestClassifySGRIgnoresRGBChannelValuesZeroAndFortyNine(t *testing.T) {
	cases := []struct {
		params string
		want   sgrEffect
	}{
		{"", sgrPureReset},
		{"0", sgrPureReset},
		{"49", sgrRestoreBg},
		{"0;31", sgrRestoreBg},
		{"0;48;2;10;20;30", sgrNone},
		{"38;2;0;49;0", sgrNone},
		{"48;2;0;49;0", sgrNone},
		{"38;5;0", sgrNone},
		{"38;2;255;0;0;1", sgrNone},
		{"38;2;255;0;0;49", sgrRestoreBg},
	}
	for _, tc := range cases {
		if got := classifySGR(tc.params); got != tc.want {
			t.Errorf("classifySGR(%q) = %v, want %v", tc.params, got, tc.want)
		}
	}
}

func TestFormatHintsSkipsEmptyAndPacksCompleteHints(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	hints := []Hint{
		{Key: "", Desc: ""},
		{Key: "y/Y", Desc: "yes"},
		{Key: "n/N", Desc: "no"},
		{Key: "enter/space", Desc: "confirm"},
		{Key: "esc", Desc: "cancel"},
	}

	narrow := ansi.Strip(FormatHints(hints, 30))
	if !strings.Contains(narrow, "y/Y yes") || !strings.Contains(narrow, "n/N no") || !strings.Contains(narrow, "esc cancel") {
		t.Fatalf("narrow hints should pack fitting hints including esc cancel, got %q", narrow)
	}
	if strings.Contains(narrow, "enter/space") {
		t.Fatalf("too-wide hint should be omitted rather than overflowing, got %q", narrow)
	}
	if ansi.StringWidth(narrow) > 30 {
		t.Fatalf("narrow hints width = %d, want <= 30 (%q)", ansi.StringWidth(narrow), narrow)
	}
}

func TestHintsFromBindingsHonorsEnabledState(t *testing.T) {
	enabled := key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close"))
	disabled := key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy HTML"), key.WithDisabled())

	got := HintsFromBindings([]key.Binding{enabled, disabled})
	if len(got) != 1 || got[0].Key != "esc" || got[0].Desc != "close" {
		t.Fatalf("HintsFromBindings = %+v, want only enabled binding", got)
	}
}

func TestWrapTextWrapsWordsAndLongTokens(t *testing.T) {
	url := "https://jenkins.internal.example.com/job/DevTeam/job/Frontend/job/mobile-app/145/wfapi/describe"
	wrapped := WrapText("Failed to reach:\n"+url, 32)
	for i, line := range strings.Split(wrapped, "\n") {
		if w := ansi.StringWidth(line); w > 32 {
			t.Errorf("line %d width = %d, want <= 32 (%q)", i, w, line)
		}
	}
	if !strings.Contains(wrapped, "Failed to reach:\n") {
		t.Fatalf("explicit newline was not preserved: %q", wrapped)
	}
}

func TestCompositorOverlayCoversUnderlyingPage(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	bgPage := strings.Repeat(strings.Repeat("X", 80)+"\n", 15)
	dlg := Render(Options{
		Title:       "Confirm",
		Width:       40,
		FooterHints: []Hint{{Key: "esc", Desc: "cancel"}},
	}, Section{Body: "Proceed?"})

	comp := lipgloss.NewCompositor(
		lipgloss.NewLayer(bgPage),
		lipgloss.NewLayer(dlg).X(20).Y(2),
	)
	rendered := ansi.Strip(comp.Render())
	lines := strings.Split(rendered, "\n")
	// Inside the dialog's horizontal span (cols 20..59) on dialog body rows, no 'X' should appear.
	for row := 2; row < 2+lipgloss.Height(dlg); row++ {
		slice := lines[row][20:60]
		if strings.Contains(slice, "X") {
			t.Fatalf("underlying page bled through dialog at row %d: %q", row, slice)
		}
	}
}

func TestDefaultSurfaceUsesGeneralTransparentConfig(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })
	out := Render(Options{
		Title:       "Command Palette",
		Subtitle:    "3 items",
		BottomRight: "1-2/3",
		Width:       50,
		FooterHints: []Hint{{Key: "enter", Desc: "run"}, {Key: "esc", Desc: "cancel"}},
	},
		Section{Body: "> filter"},
		Section{Body: "Search Jenkins\nMy Runs", FullWidth: true},
	)

	if strings.Contains(out, "[48;") || strings.Contains(out, ";48;") {
		t.Fatalf("default transparent dialog surface painted a background SGR:\n%q", out)
	}
	for name, sample := range map[string]string{
		"Surface":     Surface().Render("text"),
		"Muted":       Muted().Render("muted"),
		"Divider":     Divider(20),
		"FormatHints": FormatHints([]Hint{{Key: "esc", Desc: "close"}}, 30),
	} {
		if strings.Contains(sample, "[48;") || strings.Contains(sample, ";48;") {
			t.Fatalf("%s painted a background SGR with default transparent config: %q", name, sample)
		}
	}
	plain := ansi.Strip(out)
	lines := strings.Split(plain, "\n")
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != 50 {
			t.Errorf("line %d width = %d, want 50 (%q)", i, w, line)
		}
	}
	if !strings.HasPrefix(lines[0], "╭─ Command Palette ") || !strings.Contains(lines[len(lines)-1], "1-2/3") {
		t.Fatalf("unexpected border formatting:\n%s", plain)
	}
}

func TestVerticalBreathingPaddingAndCompactShedding(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	roomy := ansi.Strip(Render(Options{
		Title:        "Select Jenkins server",
		Width:        50,
		WindowHeight: 24,
		FooterHints:  []Hint{{Key: "enter", Desc: "connect"}},
	}, Section{Body: "Local\nLocal B", FullWidth: true}))

	lines := strings.Split(roomy, "\n")
	if strings.TrimSpace(strings.Trim(lines[1], "│")) != "" {
		t.Fatalf("expected top breathing row below top border:\n%s", roomy)
	}
	// Footer is lines[len-2], footer divider is lines[len-3], bottom breathing row is lines[len-4].
	if strings.TrimSpace(strings.Trim(lines[len(lines)-4], "│")) != "" {
		t.Fatalf("expected bottom breathing row above footer divider:\n%s", roomy)
	}

	// Tight viewport sheds decorative breathing rows before clipping content.
	tight := ansi.Strip(Render(Options{
		Title:        "Select Jenkins server",
		Width:        50,
		WindowHeight: 9, // MaxOverlayHeight = 6 -> 4 inner rows (2 rows + divider + footer)
		FooterHints:  []Hint{{Key: "enter", Desc: "connect"}},
	}, Section{Body: "Local\nLocal B", FullWidth: true}))

	if !strings.Contains(tight, "Local") || !strings.Contains(tight, "Local B") || !strings.Contains(tight, "enter connect") {
		t.Fatalf("tight viewport dropped real content instead of shedding padding:\n%s", tight)
	}
	if got := len(strings.Split(tight, "\n")); got != MaxOverlayHeight(9) {
		t.Fatalf("tight height = %d, want %d:\n%s", got, MaxOverlayHeight(9), tight)
	}
}

func TestBodyHeightBudget(t *testing.T) {
	cases := []struct {
		name         string
		windowHeight int
		reservedRows int
		hasFooter    bool
		want         int
	}{
		{name: "unmeasured zero", windowHeight: 0, reservedRows: 2, hasFooter: true, want: 0},
		{name: "unmeasured negative", windowHeight: -5, reservedRows: 0, hasFooter: false, want: 0},
		// windowHeight=6 -> MaxOverlayHeight=3 -> maxInnerH=1
		{name: "tiny maxInnerH=1", windowHeight: 6, reservedRows: 0, hasFooter: true, want: 1},
		// windowHeight=7 -> MaxOverlayHeight=4 -> maxInnerH=2
		{name: "compact maxInnerH=2", windowHeight: 7, reservedRows: 0, hasFooter: true, want: 2},
		// windowHeight=8 -> MaxOverlayHeight=5 -> maxInnerH=3 (footer drops divider: reserved=1)
		{name: "compact maxInnerH=3 footer", windowHeight: 8, reservedRows: 0, hasFooter: true, want: 2},
		// windowHeight=9 -> MaxOverlayHeight=6 -> maxInnerH=4 (footer keeps divider: reserved=2)
		{name: "compact maxInnerH=4 footer", windowHeight: 9, reservedRows: 0, hasFooter: true, want: 2},
		// windowHeight=12 -> MaxOverlayHeight=9 -> maxInnerH=7 (remaining=5 < 6, no breathing pad)
		{name: "just below breathing threshold", windowHeight: 12, reservedRows: 0, hasFooter: true, want: 5},
		// windowHeight=13 -> MaxOverlayHeight=10 -> maxInnerH=8 (remaining=6 >= 6, reserve 2 breathing rows)
		{name: "at breathing threshold", windowHeight: 13, reservedRows: 0, hasFooter: true, want: 4},
		// command palette with input + divider (reserved=2) on windowHeight=11 (maxInnerH=6)
		{name: "palette compact", windowHeight: 11, reservedRows: 2, hasFooter: true, want: 2},
		// command palette with input + divider (reserved=2) on windowHeight=15 (maxInnerH=10, remaining=6)
		{name: "palette breathing", windowHeight: 15, reservedRows: 2, hasFooter: true, want: 4},
		// server setup without footer and with status section (reserved=3) on windowHeight=14 (maxInnerH=9)
		{name: "no footer with reserved status", windowHeight: 14, reservedRows: 3, hasFooter: false, want: 4},
		// negative reserved treated as 0
		{name: "negative reserved clamped", windowHeight: 13, reservedRows: -3, hasFooter: true, want: 4},
		// excessive reserved clamps to 1
		{name: "reserved exceeds inner height", windowHeight: 10, reservedRows: 20, hasFooter: true, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BodyHeightBudget(tc.windowHeight, tc.reservedRows, tc.hasFooter); got != tc.want {
				t.Fatalf("BodyHeightBudget(%d, %d, %v) = %d, want %d", tc.windowHeight, tc.reservedRows, tc.hasFooter, got, tc.want)
			}
		})
	}
}

func TestDimensionHelpers(t *testing.T) {
	t.Run("Width", func(t *testing.T) {
		cases := []struct {
			windowW int
			want    int
		}{
			{0, 40},
			{-10, 40},
			{2, MinWidth},
			{6, MinWidth},
			{12, 8},
			{90, 60},
			{180, 100},
		}
		for _, tc := range cases {
			if got := Width(tc.windowW); got != tc.want {
				t.Errorf("Width(%d) = %d, want %d", tc.windowW, got, tc.want)
			}
		}
	})

	t.Run("Height", func(t *testing.T) {
		cases := []struct {
			windowH int
			want    int
		}{
			{0, 8},
			{-5, 8},
			{4, 3},
			{5, 3},
			{10, 6},
			{24, 12},
			{80, 30},
		}
		for _, tc := range cases {
			if got := Height(tc.windowH); got != tc.want {
				t.Errorf("Height(%d) = %d, want %d", tc.windowH, got, tc.want)
			}
		}
	})

	t.Run("ClampWidth", func(t *testing.T) {
		cases := []struct {
			natural int
			windowW int
			want    int
		}{
			{20, 0, 40},
			{120, 0, 120},
			{30, 6, MinWidth},
			{30, 20, 16},
			{20, 80, 40},
			{55, 80, 55},
			{120, 80, 76},
			{120, 140, 100},
		}
		for _, tc := range cases {
			if got := ClampWidth(tc.natural, tc.windowW); got != tc.want {
				t.Errorf("ClampWidth(%d, %d) = %d, want %d", tc.natural, tc.windowW, got, tc.want)
			}
		}
	})

	t.Run("ContentWidth", func(t *testing.T) {
		cases := []struct {
			outerW int
			want   int
		}{
			{-4, 1},
			{0, 1},
			{4, 1},
			{6, 1},
			{7, 1},
			{8, 2},
			{40, 34},
		}
		for _, tc := range cases {
			if got := ContentWidth(tc.outerW); got != tc.want {
				t.Errorf("ContentWidth(%d) = %d, want %d", tc.outerW, got, tc.want)
			}
		}
	})
}

func TestRowLayoutAndPadRow(t *testing.T) {
	t.Run("NewRowLayout metrics", func(t *testing.T) {
		cases := []struct {
			outerW int
			want   RowLayout
		}{
			{40, RowLayout{OuterW: 40, InnerW: 38, PadX: 2, ContentW: 34}},
			{7, RowLayout{OuterW: 7, InnerW: 5, PadX: 2, ContentW: 1}},
			{6, RowLayout{OuterW: 6, InnerW: 4, PadX: 1, ContentW: 2}},
			{4, RowLayout{OuterW: 4, InnerW: 2, PadX: 0, ContentW: 2}},
			{2, RowLayout{OuterW: 2, InnerW: 2, PadX: 0, ContentW: 2}},
		}
		for _, tc := range cases {
			if got := NewRowLayout(tc.outerW); got != tc.want {
				t.Errorf("NewRowLayout(%d) = %+v, want %+v", tc.outerW, got, tc.want)
			}
		}
	})

	t.Run("PadRow fills exact InnerW with styled inset and trailing pad", func(t *testing.T) {
		layout := NewRowLayout(30) // InnerW=28, PadX=2, ContentW=24
		base := lipgloss.NewStyle().Background(color.RGBA{R: 30, G: 40, B: 50, A: 255})
		body := base.Foreground(color.RGBA{R: 255, G: 255, B: 255, A: 255}).Render("selected item")

		got := layout.PadRow(body, base)
		if w := ansi.StringWidth(got); w != layout.InnerW {
			t.Fatalf("PadRow width = %d, want %d (%q)", w, layout.InnerW, got)
		}
		plain := ansi.Strip(got)
		if !strings.HasPrefix(plain, "  selected item") {
			t.Fatalf("PadRow missing PadX left inset: %q", plain)
		}
		wantRightSpaces := layout.InnerW - layout.PadX - ansi.StringWidth("selected item")
		if !strings.HasSuffix(plain, strings.Repeat(" ", wantRightSpaces)) {
			t.Fatalf("PadRow missing trailing spaces: %q", plain)
		}
		bgPrefix := base.Render("  ")
		if !strings.HasPrefix(got, bgPrefix) {
			t.Fatalf("PadRow left inset did not use base style: %q", got)
		}
		if wantRightSpaces > 0 && !strings.HasSuffix(got, base.Render(strings.Repeat(" ", wantRightSpaces))) {
			t.Fatalf("PadRow right fill did not use base style: %q", got)
		}
	})

	t.Run("PadRow handles body filling inner width", func(t *testing.T) {
		layout := NewRowLayout(20) // InnerW=18, PadX=2
		base := lipgloss.NewStyle()
		body := strings.Repeat("x", layout.InnerW-layout.PadX)

		got := layout.PadRow(body, base)
		if w := ansi.StringWidth(got); w != layout.InnerW {
			t.Fatalf("PadRow width = %d, want %d (%q)", w, layout.InnerW, got)
		}
		if ansi.Strip(got) != "  "+body {
			t.Fatalf("PadRow = %q, want %q", ansi.Strip(got), "  "+body)
		}
	})
}

func TestClampScroll(t *testing.T) {
	cases := []struct {
		name       string
		cursor     int
		offset     int
		count      int
		limit      int
		wantCursor int
		wantOffset int
	}{
		{name: "empty list resets both", cursor: 3, offset: 2, count: 0, limit: 5, wantCursor: 0, wantOffset: 0},
		{name: "negative cursor clamped to zero", cursor: -4, offset: 2, count: 10, limit: 5, wantCursor: 0, wantOffset: 0},
		{name: "overflow cursor clamped to last", cursor: 25, offset: 0, count: 10, limit: 4, wantCursor: 9, wantOffset: 6},
		{name: "cursor above viewport scrolls up", cursor: 2, offset: 5, count: 12, limit: 4, wantCursor: 2, wantOffset: 2},
		{name: "cursor below viewport scrolls down", cursor: 7, offset: 2, count: 12, limit: 4, wantCursor: 7, wantOffset: 4},
		{name: "cursor inside viewport keeps offset", cursor: 4, offset: 2, count: 12, limit: 4, wantCursor: 4, wantOffset: 2},
		{name: "non-positive limit treated as one", cursor: 5, offset: 2, count: 10, limit: 0, wantCursor: 5, wantOffset: 5},
		{name: "count smaller than limit clamps offset to zero", cursor: 2, offset: 3, count: 4, limit: 8, wantCursor: 2, wantOffset: 0},
		{name: "offset past maxOffset clamped", cursor: 8, offset: 9, count: 10, limit: 4, wantCursor: 8, wantOffset: 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotCursor, gotOffset := ClampScroll(tc.cursor, tc.offset, tc.count, tc.limit)
			if gotCursor != tc.wantCursor || gotOffset != tc.wantOffset {
				t.Fatalf("ClampScroll(%d, %d, %d, %d) = (%d, %d), want (%d, %d)",
					tc.cursor, tc.offset, tc.count, tc.limit,
					gotCursor, gotOffset, tc.wantCursor, tc.wantOffset,
				)
			}
		})
	}
}

func TestApplyScrollKey(t *testing.T) {
	cases := []struct {
		name   string
		offset int
		maxOff int
		page   int
		key    string
		want   int
	}{
		{name: "down increments", offset: 3, maxOff: 10, page: 5, key: "down", want: 4},
		{name: "j increments", offset: 3, maxOff: 10, page: 5, key: "j", want: 4},
		{name: "down clamps at maxOff", offset: 10, maxOff: 10, page: 5, key: "down", want: 10},
		{name: "up decrements", offset: 3, maxOff: 10, page: 5, key: "up", want: 2},
		{name: "k decrements", offset: 3, maxOff: 10, page: 5, key: "k", want: 2},
		{name: "up clamps at zero", offset: 0, maxOff: 10, page: 5, key: "up", want: 0},
		{name: "pgdown jumps page", offset: 2, maxOff: 10, page: 5, key: "pgdown", want: 7},
		{name: "pgdown clamps at maxOff", offset: 8, maxOff: 10, page: 5, key: "pgdown", want: 10},
		{name: "pgup jumps back page", offset: 7, maxOff: 10, page: 5, key: "pgup", want: 2},
		{name: "pgup clamps at zero", offset: 2, maxOff: 10, page: 5, key: "pgup", want: 0},
		{name: "home jumps to start", offset: 7, maxOff: 10, page: 5, key: "home", want: 0},
		{name: "g jumps to start", offset: 7, maxOff: 10, page: 5, key: "g", want: 0},
		{name: "end jumps to maxOff", offset: 2, maxOff: 10, page: 5, key: "end", want: 10},
		{name: "G jumps to maxOff", offset: 2, maxOff: 10, page: 5, key: "G", want: 10},
		{name: "unknown key is no-op", offset: 4, maxOff: 10, page: 5, key: "enter", want: 4},
		{name: "zero maxOff is no-op", offset: 0, maxOff: 0, page: 5, key: "down", want: 0},
		{name: "negative maxOff is no-op", offset: 2, maxOff: -3, page: 5, key: "end", want: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ApplyScrollKey(tc.offset, tc.maxOff, tc.page, tc.key); got != tc.want {
				t.Fatalf("ApplyScrollKey(%d, %d, %d, %q) = %d, want %d",
					tc.offset, tc.maxOff, tc.page, tc.key, got, tc.want)
			}
		})
	}
}

func TestInputListBudget(t *testing.T) {
	cases := []struct {
		name        string
		windowH     int
		total       int
		wantInput   bool
		wantDivider bool
		wantLimit   int
	}{
		{name: "unmeasured zero window empty list", windowH: 0, total: 0, wantInput: true, wantDivider: true, wantLimit: 1},
		{name: "unmeasured negative window uses total", windowH: -2, total: 9, wantInput: true, wantDivider: true, wantLimit: 9},
		{name: "tall terminal threshold maxInnerH=5", windowH: 10, total: 20, wantInput: true, wantDivider: true, wantLimit: BodyHeightBudget(10, 2, true)},
		{name: "tall terminal roomy", windowH: 20, total: 50, wantInput: true, wantDivider: true, wantLimit: BodyHeightBudget(20, 2, true)},
		{name: "tight terminal maxInnerH=2", windowH: 7, total: 20, wantInput: true, wantDivider: false, wantLimit: 1},
		{name: "tight terminal maxInnerH=4", windowH: 9, total: 20, wantInput: true, wantDivider: false, wantLimit: 1},
		{name: "tiny terminal maxInnerH=1", windowH: 6, total: 20, wantInput: false, wantDivider: false, wantLimit: 1},
		{name: "tiny terminal windowHeight=4", windowH: 4, total: 20, wantInput: false, wantDivider: false, wantLimit: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotInput, gotDiv, gotLimit := InputListBudget(tc.windowH, tc.total)
			if gotInput != tc.wantInput || gotDiv != tc.wantDivider || gotLimit != tc.wantLimit {
				t.Fatalf("InputListBudget(%d, %d) = (%v, %v, %d), want (%v, %v, %d)",
					tc.windowH, tc.total, gotInput, gotDiv, gotLimit, tc.wantInput, tc.wantDivider, tc.wantLimit)
			}
		})
	}
}

func TestRenderNaturalWidthResolution(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	t.Run("short body expands to modal minimum width", func(t *testing.T) {
		view := Render(Options{Title: "Hi", WindowWidth: 80}, Section{Body: "ok"})
		firstLine, _, _ := strings.Cut(ansi.Strip(view), "\n")
		if got := ansi.StringWidth(firstLine); got != 40 {
			t.Fatalf("natural width = %d, want 40", got)
		}
	})

	t.Run("medium body sizes to content plus section frame", func(t *testing.T) {
		paddedBody := strings.Repeat("a", 50)
		paddedView := Render(Options{Title: "Padded", WindowWidth: 100}, Section{Body: paddedBody})
		paddedWidth := ansi.StringWidth(strings.Split(ansi.Strip(paddedView), "\n")[0])
		if paddedWidth != 50+HorizontalFrame {
			t.Fatalf("padded natural width = %d, want %d", paddedWidth, 50+HorizontalFrame)
		}

		fullBody := strings.Repeat("b", 50)
		fullView := Render(Options{Title: "Full", WindowWidth: 100}, Section{Body: fullBody, FullWidth: true})
		fullWidth := ansi.StringWidth(strings.Split(ansi.Strip(fullView), "\n")[0])
		if fullWidth != 50+2 {
			t.Fatalf("full-width natural width = %d, want %d", fullWidth, 50+2)
		}
	})

	t.Run("long body clamps to WindowWidth margin", func(t *testing.T) {
		longBody := strings.Repeat("x", 120)
		view := Render(Options{Title: "Long", WindowWidth: 80}, Section{Body: longBody})
		for i, line := range strings.Split(ansi.Strip(view), "\n") {
			if got := ansi.StringWidth(line); got != 76 {
				t.Fatalf("line %d width = %d, want 76 (WindowWidth-4)", i, got)
			}
		}
	})
}

func TestRenderClipsPinnedSectionTallerThanMaxHeight(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	t.Run("padded pinned section appends or truncates with ellipsis", func(t *testing.T) {
		// MaxHeight=5 -> maxInnerH=3. Both short and long last-kept lines are exercised.
		shortView := Render(Options{
			Title:     "Pinned",
			Width:     40,
			MaxHeight: 5,
		}, Section{
			Body:   "row 1\nrow 2\nrow 3\nrow 4\nrow 5",
			Pinned: true,
		})
		shortLines := strings.Split(ansi.Strip(shortView), "\n")
		if len(shortLines) != 5 {
			t.Fatalf("short clipped height = %d, want 5:\n%s", len(shortLines), strings.Join(shortLines, "\n"))
		}
		if !strings.Contains(shortLines[len(shortLines)-2], "row 3…") {
			t.Fatalf("expected short pinned row to gain trailing ellipsis, got %q", shortLines[len(shortLines)-2])
		}
		if strings.Contains(strings.Join(shortLines, "\n"), "row 4") {
			t.Fatalf("overflow pinned rows should be clipped:\n%s", strings.Join(shortLines, "\n"))
		}

		wideLine := strings.Repeat("w", 40) // > ContentWidth(40)=34
		wideView := Render(Options{
			Title:     "Pinned Wide",
			Width:     40,
			MaxHeight: 5,
		}, Section{
			Body:   "one\ntwo\n" + wideLine + "\nfour",
			Pinned: true,
		})
		wideLines := strings.Split(ansi.Strip(wideView), "\n")
		if len(wideLines) != 5 {
			t.Fatalf("wide clipped height = %d, want 5", len(wideLines))
		}
		lastRow := wideLines[len(wideLines)-2]
		if !strings.Contains(lastRow, "…") {
			t.Fatalf("wide pinned row should truncate with ellipsis, got %q", lastRow)
		}
		if w := ansi.StringWidth(lastRow); w != 40 {
			t.Fatalf("wide clipped row outer width = %d, want 40", w)
		}
	})

	t.Run("full-width multi-section pinned overflow drops dividers and clips", func(t *testing.T) {
		view := Render(Options{
			Title:     "Multi Pinned",
			Width:     30,
			MaxHeight: 5, // maxInnerH=3
		},
			Section{Body: "p1", Pinned: true, FullWidth: true},
			Section{Body: "p2\np3\np4", Pinned: true, FullWidth: true},
		)
		lines := strings.Split(ansi.Strip(view), "\n")
		if len(lines) != 5 {
			t.Fatalf("height = %d, want 5:\n%s", len(lines), strings.Join(lines, "\n"))
		}
		plain := strings.Join(lines, "\n")
		if !strings.Contains(plain, "p1") || !strings.Contains(plain, "p2") || !strings.Contains(plain, "p3…") {
			t.Fatalf("expected p1, p2, p3… after dropping divider and clipping:\n%s", plain)
		}
	})
}

func TestRenderFlattensMultilineBorderLabels(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	view := Render(Options{
		Title:       "Build\r\nAlert",
		Note:        "step\n1",
		Subtitle:    "host\rdown",
		BottomRight: "1\n/\r\n3",
		Width:       60,
	}, Section{Body: "body"})

	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) != 5 { // top + pad + body + pad + bottom
		t.Fatalf("multiline border labels broke frame row count: got %d lines:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != 60 {
			t.Errorf("line %d width = %d, want 60 (%q)", i, w, line)
		}
	}
	if !strings.Contains(lines[0], "Build Alert") || !strings.Contains(lines[0], "step 1") || !strings.Contains(lines[0], "host down") {
		t.Fatalf("top border did not flatten labels: %q", lines[0])
	}
	if !strings.Contains(lines[len(lines)-1], "1 / 3") {
		t.Fatalf("bottom border did not flatten label: %q", lines[len(lines)-1])
	}
}

func TestRenderStyledBorderLabelsOnTransparentAndOpaqueThemes(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	theme := styles.GetTheme()
	prevDialogBg := theme.DialogBackground
	t.Cleanup(func() {
		theme.DialogBackground = prevDialogBg
		styles.SwitchTheme(prevTheme)
	})

	styledSub := lipgloss.NewStyle().Foreground(theme.Error).Render("3 errors")
	styledBottom := lipgloss.NewStyle().Foreground(theme.Success).Render("ready") +
		"\x1b[0m " +
		lipgloss.NewStyle().Foreground(theme.Warning).Render("2/5")

	t.Run("transparent DialogBackground preserves ANSI label without background SGR", func(t *testing.T) {
		theme.DialogBackground = nil
		view := Render(Options{
			Title:       "Status",
			Subtitle:    styledSub,
			BottomRight: styledBottom,
			Width:       56,
		}, Section{Body: "details"})

		if strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
			t.Fatalf("transparent theme injected background SGR:\n%q", view)
		}
		lines := strings.Split(view, "\n")
		if !strings.Contains(lines[0], styledSub) {
			t.Fatalf("top border did not preserve pre-styled subtitle: %q", lines[0])
		}
		if !strings.Contains(lines[len(lines)-1], styledBottom) {
			t.Fatalf("bottom border did not preserve pre-styled bottom-right: %q", lines[len(lines)-1])
		}
		for i, line := range lines {
			if w := ansi.StringWidth(line); w != 56 {
				t.Errorf("line %d width = %d, want 56", i, w)
			}
		}
	})

	t.Run("opaque DialogBackground injects surface background into styled labels", func(t *testing.T) {
		theme.DialogBackground = color.RGBA{R: 25, G: 29, B: 36, A: 255}
		surfaceSeq := sgrSurface(theme.FgBase, theme.DialogBackground)
		bgCode := strings.TrimPrefix(sgrBg(theme.DialogBackground), "\x1b[")

		view := Render(Options{
			Title:       "Status",
			Subtitle:    styledSub,
			BottomRight: styledBottom,
			Width:       56,
		}, Section{Body: "details"})

		lines := strings.Split(view, "\n")
		for i, line := range lines {
			if !strings.Contains(line, bgCode) {
				t.Errorf("line %d missing DialogBackground %q: %q", i, bgCode, line)
			}
			if w := ansi.StringWidth(line); w != 56 {
				t.Errorf("line %d width = %d, want 56", i, w)
			}
		}
		top := lines[0]
		if !strings.Contains(top, surfaceSeq) {
			t.Fatalf("top border styled subtitle missing surface sequence %q: %q", surfaceSeq, top)
		}
		bot := lines[len(lines)-1]
		if !strings.Contains(bot, "\x1b[0m"+surfaceSeq+" ") {
			t.Fatalf("bottom border reset did not restore surface sequence %q: %q", surfaceSeq, bot)
		}
	})
}

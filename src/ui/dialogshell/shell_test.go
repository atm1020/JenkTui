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

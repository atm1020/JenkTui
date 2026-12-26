package themeselector

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	colortheme "github.com/atm1020/jenktui/src/theme"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func resetThemes(t *testing.T, active styles.ThemeType) {
	t.Helper()
	prev := styles.GetCurrentThemeType()
	styles.SetThemeDefinitions(colortheme.LoadAll(""))
	styles.SwitchTheme(active)
	t.Cleanup(func() {
		styles.SetThemeDefinitions(colortheme.LoadAll(""))
		styles.SwitchTheme(prev)
	})
}

func newTestDialog(t *testing.T, width, height int, current styles.ThemeType) *ThemeSelectorDialog {
	t.Helper()
	cfg := config.GetDefaultConfig()
	return NewThemeSelectorDialog(&appcontext.ProgramContext{Config: cfg}, width, height, current)
}

func findLineContaining(s, substr string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

func TestThemeSelectorRendersInFramedDialogShellAndSelectsCurrentTheme(t *testing.T) {
	resetThemes(t, styles.TokyoNight)

	d := newTestDialog(t, 100, 30, styles.TokyoNight)
	if got := len(d.themes); got != 11 {
		t.Fatalf("theme item count = %d, want 11", got)
	}
	selected, ok := d.selectedItem()
	if !ok || selected.themeType != styles.TokyoNight {
		t.Fatalf("selected theme = %q (ok=%v), want %q", selected.themeType, ok, styles.TokyoNight)
	}

	plain := ansi.Strip(d.View())
	lines := strings.Split(plain, "\n")
	if len(lines) < 6 {
		t.Fatalf("expected framed dialog with rows and footer hints:\n%s", plain)
	}
	if !strings.HasPrefix(lines[0], "╭─ Select Theme ") || !strings.Contains(lines[0], "11 themes") || !strings.HasSuffix(lines[0], "╮") {
		t.Fatalf("unexpected top border: %q", lines[0])
	}
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "╰") || !strings.HasSuffix(last, "╯") {
		t.Fatalf("unexpected bottom border: %q", last)
	}
	outerW := ansi.StringWidth(lines[0])
	divider := "│" + strings.Repeat("─", outerW-2) + "│"
	if !strings.Contains(plain, divider) {
		t.Fatalf("expected full-width footer divider:\n%s", plain)
	}
	if !strings.Contains(plain, " · ") || !strings.Contains(plain, "/ filter") || !strings.Contains(plain, "ctrl+c close") {
		t.Fatalf("expected dialogshell footer hints with filter and close hints:\n%s", plain)
	}

	tokyoRow := findLineContaining(plain, "Tokyo Night")
	if !strings.Contains(tokyoRow, "▸") || !strings.Contains(tokyoRow, "● Tokyo Night") || !strings.Contains(tokyoRow, "current") {
		t.Fatalf("expected active/current markers on Tokyo Night row: %q", tokyoRow)
	}
	githubRow := findLineContaining(plain, "GitHub Dark")
	if strings.Contains(githubRow, "▸") || !strings.Contains(githubRow, "○ GitHub Dark") {
		t.Fatalf("expected non-current marker on GitHub Dark row: %q", githubRow)
	}

	var _ util.JenkTuiDialogModel = d
}

func TestThemeSelectorLivePreviewCancelRevertsAndConfirmEmitsChange(t *testing.T) {
	resetThemes(t, styles.Github)

	d := newTestDialog(t, 100, 30, styles.Github)

	// Moving down from GitHub Dark lands on Gruvbox and previews immediately.
	_, cmd := d.Update(tea.KeyPressMsg{Code: 'j'})
	if cmd == nil {
		t.Fatal("down key returned nil command")
	}
	if _, ok := cmd().(util.ThemePreviewMsg); !ok {
		t.Fatalf("down key emitted %T, want ThemePreviewMsg", cmd())
	}
	if got := styles.GetCurrentThemeType(); got != styles.Gruvbox {
		t.Fatalf("live preview theme = %q, want %q", got, styles.Gruvbox)
	}

	// Confirming emits ThemeChangedMsg with the previewed theme.
	_, confirmCmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if confirmCmd == nil {
		t.Fatal("enter key returned nil command")
	}
	changed, ok := confirmCmd().(util.ThemeChangedMsg)
	if !ok || changed.ThemeType != styles.Gruvbox {
		t.Fatalf("confirm emitted %#v, want ThemeChangedMsg{Gruvbox}", confirmCmd())
	}

	// Reopening and cancelling after moving reverts to the prior theme.
	styles.SwitchTheme(styles.Github)
	d2 := newTestDialog(t, 100, 30, styles.Github)
	_, _ = d2.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := styles.GetCurrentThemeType(); got != styles.Gruvbox {
		t.Fatalf("preview theme = %q, want %q", got, styles.Gruvbox)
	}
	_, closeCmd := d2.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if closeCmd == nil {
		t.Fatal("close key returned nil command")
	}
	if _, ok := closeCmd().(util.CloseDialogMsg); !ok {
		t.Fatalf("close emitted %T, want CloseDialogMsg", closeCmd())
	}
	if got := styles.GetCurrentThemeType(); got != styles.Github {
		t.Fatalf("theme after cancel = %q, want reverted %q", got, styles.Github)
	}
}

func TestThemeFilterAcceptsConfiguredNavigationLettersAndPreviews(t *testing.T) {
	resetThemes(t, styles.Github)

	d := newTestDialog(t, 100, 30, styles.Github)

	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !d.filtering {
		t.Fatal("slash did not start inline filtering")
	}

	// Configured navigation letter 'k' must go into the filter input.
	_, _ = d.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if got := d.filterInput.Value(); got != "k" {
		t.Fatalf("filter value = %q, want %q", got, "k")
	}

	// Esc clears filter and returns to browse mode.
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if d.filtering || d.filterInput.Value() != "" {
		t.Fatalf("esc did not clear filter: filtering=%v value=%q", d.filtering, d.filterInput.Value())
	}

	// Filter for "gruv", accept filter with Enter, then confirm with Enter.
	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "gruv" {
		_, _ = d.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got := styles.GetCurrentThemeType(); got != styles.Gruvbox {
		t.Fatalf("filtered preview theme = %q, want %q", got, styles.Gruvbox)
	}
	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "1/11 themes") || !strings.Contains(plain, "Gruvbox") {
		t.Fatalf("expected filtered subtitle and Gruvbox match:\n%s", plain)
	}

	_, applyCmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if applyCmd != nil || d.filtering {
		t.Fatalf("first Enter should apply filter without closing: filtering=%v cmd=%v", d.filtering, applyCmd)
	}
	_, confirmCmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if confirmCmd == nil {
		t.Fatal("second Enter returned nil command")
	}
	changed, ok := confirmCmd().(util.ThemeChangedMsg)
	if !ok || changed.ThemeType != styles.Gruvbox {
		t.Fatalf("confirm emitted %#v, want ThemeChangedMsg{Gruvbox}", confirmCmd())
	}

	// Cancel while actively filtering still reverts to prior theme.
	styles.SwitchTheme(styles.Github)
	d2 := newTestDialog(t, 100, 30, styles.Github)
	_, _ = d2.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "nord" {
		_, _ = d2.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got := styles.GetCurrentThemeType(); got != styles.Nord {
		t.Fatalf("filtered preview = %q, want Nord", got)
	}
	_, cancelCmd := d2.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cancelCmd == nil {
		t.Fatal("ctrl+c during filter returned nil command")
	}
	if _, ok := cancelCmd().(util.CloseDialogMsg); !ok {
		t.Fatalf("ctrl+c during filter emitted %T, want CloseDialogMsg", cancelCmd())
	}
	if got := styles.GetCurrentThemeType(); got != styles.Github {
		t.Fatalf("theme after cancel during filter = %q, want GitHub Dark", got)
	}

	// Unmatched filter query renders empty state safely.
	d3 := newTestDialog(t, 100, 30, styles.Github)
	_, _ = d3.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "zzzzzz" {
		_, _ = d3.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if emptyView := ansi.Strip(d3.View()); !strings.Contains(emptyView, "No matching themes") {
		t.Fatalf("expected empty-match message:\n%s", emptyView)
	}
}

func TestThemeSelectorClampsAndScrollsAcrossNarrowAndShortViewports(t *testing.T) {
	resetThemes(t, styles.TokyoNight)

	d := newTestDialog(t, 80, 11, styles.TokyoNight)
	w, h := d.Dimensions()
	maxH := dialogshell.MaxOverlayHeight(11)
	if w > 80 || h > maxH {
		t.Fatalf("dialog %dx%d exceeds overlay bounds 80x%d", w, h, maxH)
	}
	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "Tokyo Night") || !strings.Contains(plain, "/11") {
		t.Fatalf("expected active Tokyo Night visible with scroll range:\n%s", plain)
	}

	// Scroll to the top of the catalog.
	for range len(d.themes) {
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	}
	top := ansi.Strip(d.View())
	firstTheme := d.themes[0].name
	if !strings.Contains(top, firstTheme) || !strings.Contains(top, "1-") {
		t.Fatalf("expected top theme %q visible after scrolling up:\n%s", firstTheme, top)
	}

	// Narrow widths keep uniform frame width within terminal bounds.
	for _, width := range []int{44, 28, 20} {
		_, _ = d.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		narrow := ansi.Strip(d.View())
		lines := strings.Split(narrow, "\n")
		outerW := ansi.StringWidth(lines[0])
		if outerW > width {
			t.Fatalf("width=%d: outerW=%d exceeds terminal width:\n%s", width, outerW, narrow)
		}
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != outerW {
				t.Fatalf("width=%d: line %d width=%d, want %d:\n%s", width, i, got, outerW, narrow)
			}
		}
	}

	// Tiny viewport while filtering keeps active row within bounds.
	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	_, _ = d.Update(tea.WindowSizeMsg{Width: 40, Height: 7})
	tinyW, tinyH := d.Dimensions()
	if tinyW > 40 || tinyH > dialogshell.MaxOverlayHeight(7) {
		t.Fatalf("tiny filtering dialog %dx%d exceeds bounds 40x%d", tinyW, tinyH, dialogshell.MaxOverlayHeight(7))
	}
}

func TestThemeSelectorKeepsTransparentCanvasExceptSelectedRow(t *testing.T) {
	resetThemes(t, styles.Github)

	d := newTestDialog(t, 100, 30, styles.Github)
	bgLines := 0
	for line := range strings.SplitSeq(d.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	if bgLines != 1 {
		t.Fatalf("expected only the 1 selected row to paint a background SGR, got %d:\n%q", bgLines, d.View())
	}

	// Empty filter result paints zero background SGRs.
	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "no-such-theme" {
		_, _ = d.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if view := d.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty theme selector painted background SGR instead of staying transparent:\n%q", view)
	}
}

func TestThemeSelectorIncludesCustomThemesWithPreviewAndConfirm(t *testing.T) {
	resetThemes(t, styles.Github)

	configDir := t.TempDir()
	themesDir := filepath.Join(configDir, "themes")
	if err := os.MkdirAll(themesDir, 0o755); err != nil {
		t.Fatalf("mkdir themes: %v", err)
	}
	customJSON := `{"bg":"#002b36","accent":"#268bd2","bright_fg":"#fdf6e3","fg":"#839496","green":"#859900","yellow":"#b58900","red":"#dc322f"}`
	if err := os.WriteFile(filepath.Join(themesDir, "solar-custom.json"), []byte(customJSON), 0o600); err != nil {
		t.Fatalf("write custom theme: %v", err)
	}
	styles.SetThemeDefinitions(colortheme.LoadAll(configDir))
	styles.SwitchTheme(styles.Github)

	d := newTestDialog(t, 100, 30, styles.Github)
	if got := len(d.themes); got != 12 {
		t.Fatalf("theme count with custom theme = %d, want 12", got)
	}

	// Filter to the custom theme, verify live preview, then confirm.
	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "solar" {
		_, _ = d.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got := styles.GetCurrentThemeType().String(); got != "solar-custom" {
		t.Fatalf("previewed custom theme = %q, want %q", got, "solar-custom")
	}
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("confirm on custom theme returned nil command")
	}
	changed, ok := cmd().(util.ThemeChangedMsg)
	if !ok || changed.ThemeType.String() != "solar-custom" {
		t.Fatalf("confirm emitted %#v, want solar-custom", cmd())
	}
}

func TestThemeSelectorHiddenFilterInputDoesNotCaptureKeys(t *testing.T) {
	resetThemes(t, styles.Github)

	d := newTestDialog(t, 100, 30, styles.Github)
	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !d.filtering || !d.showInput {
		t.Fatalf("expected active visible filter input, got filtering=%v showInput=%v", d.filtering, d.showInput)
	}

	// Shrink to an ultra-short terminal (maxInnerH < 2) so the filter input hides.
	_, _ = d.Update(tea.WindowSizeMsg{Width: 60, Height: 6})
	if d.showInput {
		t.Fatal("expected filter input to hide on ultra-short terminal")
	}
	if !d.filtering {
		t.Fatal("expected filtering intent to stay preserved across transient resize")
	}
	for _, hint := range d.footerHints() {
		if hint.Desc == "apply" {
			t.Fatalf("hidden filter input should not advertise apply hint: %#v", d.footerHints())
		}
	}

	// Keys should browse the list rather than typing into the invisible filter input.
	startCursor := d.cursor
	_, _ = d.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if got := d.filterInput.Value(); got != "" {
		t.Fatalf("hidden filter input captured 'j': value=%q", got)
	}
	if d.cursor != startCursor+1 {
		t.Fatalf("expected 'j' to move cursor from %d to %d, got %d", startCursor, startCursor+1, d.cursor)
	}

	// Resizing back up restores the visible, active filter input.
	_, _ = d.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if !d.showInput || !d.inputActive() {
		t.Fatalf("expected filter input to resume when resized back up: filtering=%v showInput=%v", d.filtering, d.showInput)
	}
	_, _ = d.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if got := d.filterInput.Value(); got != "k" {
		t.Fatalf("expected resumed filter input to accept 'k', got %q", got)
	}

	// Starting filter while already ultra-short should not leave hidden input active.
	d2 := newTestDialog(t, 60, 6, styles.Github)
	_, _ = d2.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if d2.filtering || d2.showInput {
		t.Fatalf("expected filter not to activate when input cannot fit: filtering=%v showInput=%v", d2.filtering, d2.showInput)
	}
}

func TestThemeSelectorUsesConfiguredFilterKeybindingAndFooterHint(t *testing.T) {
	resetThemes(t, styles.Github)

	cfg := config.GetDefaultConfig()
	cfg.KeyMapConfig.Dialog.ThemeSelector.Filter = appcontext.KeyBinding{"f"}
	d := NewThemeSelectorDialog(&appcontext.ProgramContext{Config: cfg}, 100, 30, styles.Github)

	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "f filter") || strings.Contains(plain, "/ filter") {
		t.Fatalf("expected configured 'f filter' hint instead of '/ filter':\n%s", plain)
	}

	_, _ = d.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if d.filtering {
		t.Fatal("unbound '/' should not start filtering when filter is configured to 'f'")
	}

	_, _ = d.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if !d.filtering {
		t.Fatal("configured 'f' did not start filtering")
	}
}

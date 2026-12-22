package commandpalette

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

func testPalette() *Dialog {
	return New([]Entry{
		{Action: SearchJenkins, Title: "Search Jenkins", Shortcut: "ctrl+p"},
		{Action: MyRuns, Title: "My Runs", Aliases: "history", Shortcut: "m"},
		{Action: ChangeTheme, Title: "Change Theme", Aliases: "appearance", Shortcut: "ctrl+t"},
	}, 100, 30, config.GetDefaultConfig().KeyMapConfig.Dialog.CommandPalette)
}

func TestPaletteRendersInFramedDialogShell(t *testing.T) {
	d := testPalette()
	plain := ansi.Strip(d.View())
	lines := strings.Split(plain, "\n")
	if len(lines) < 7 {
		t.Fatalf("expected framed dialog with input, rows, and footer hints:\n%s", plain)
	}
	if !strings.HasPrefix(lines[0], "╭─ Command Palette ") || !strings.HasSuffix(lines[0], "╮") {
		t.Fatalf("expected title embedded in top rounded border, got %q", lines[0])
	}
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "╰") || !strings.HasSuffix(last, "╯") {
		t.Fatalf("expected rounded bottom border, got %q", last)
	}
	outerW := ansi.StringWidth(lines[0])
	innerW := outerW - 2
	divider := "│" + strings.Repeat("─", innerW) + "│"
	if strings.Count(plain, divider) != 2 {
		t.Fatalf("expected 2 full-width section dividers (below input and above footer), got %d:\n%s", strings.Count(plain, divider), plain)
	}
	if !strings.Contains(plain, "Search Jenkins") {
		t.Fatalf("expected command rows inside frame:\n%s", plain)
	}
	if !strings.Contains(plain, " · ") {
		t.Fatalf("expected dialogshell footer key hints separated by ·:\n%s", plain)
	}
}

func TestPaletteFiltersAndSelects(t *testing.T) {
	d := testPalette()
	_ = d.Init()
	t.Cleanup(func() { _ = d.CleanUp() })
	if !strings.Contains(d.View(), "ctrl+t") {
		t.Fatal("missing configured action shortcut")
	}
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	assertAction(t, d, MyRuns)
	_, _ = d.Update(tea.PasteMsg{Content: "apprnce"})
	assertAction(t, d, ChangeTheme)
	_, _ = d.Update(tea.PasteMsg{Content: "zzzzz"})
	if !strings.Contains(d.View(), "No matching commands") {
		t.Fatal("missing empty-state message")
	}
	if _, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil {
		t.Fatal("Enter should do nothing with no matches")
	}
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if msg, ok := cmd().(util.CloseDialogMsg); !ok || msg.Dialog != d {
		t.Fatal("Esc did not request dismissal of this palette")
	}
}

func assertAction(t *testing.T, d *Dialog, action Action) {
	t.Helper()
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected a selection command")
	}
	if msg, ok := cmd().(SelectedMsg); !ok || msg.Action != action || msg.Dialog != d {
		t.Fatalf("expected selection of action %v, got %+v", action, msg)
	}
}

func TestPaletteKeepsSelectionVisibleInShortWindow(t *testing.T) {
	d := testPalette()
	_, _ = d.Update(tea.WindowSizeMsg{Width: 30, Height: 11})
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	plain := ansi.Strip(d.View())
	w, h := d.Dimensions()
	if w > 30 || h > dialogshell.MaxOverlayHeight(11) || !strings.Contains(plain, "Change Theme") {
		t.Fatalf("selected row must fit within the overlay: %dx%d\n%s", w, h, plain)
	}
	if !strings.Contains(plain, "2-3/3") {
		t.Fatalf("expected scroll range indicator in bottom border:\n%s", plain)
	}

	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	plain = ansi.Strip(d.View())
	if !strings.Contains(plain, "Search Jenkins") || !strings.Contains(plain, "1-2/3") {
		t.Fatalf("scrolling back up must reveal first row and update range:\n%s", plain)
	}

	for _, height := range []int{9, 8, 7} {
		_, _ = d.Update(tea.WindowSizeMsg{Width: 30, Height: height})
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		plain = ansi.Strip(d.View())
		w, h = d.Dimensions()
		maxH := dialogshell.MaxOverlayHeight(height)
		if w > 30 || h > maxH {
			t.Fatalf("height=%d: dialog %dx%d exceeds overlay bounds 30x%d\n%s", height, w, h, maxH, plain)
		}
		if !strings.Contains(plain, "Change Theme") {
			t.Fatalf("height=%d: active row clipped out of short viewport:\n%s", height, plain)
		}
	}
}

func TestPaletteAlignsShortcutsAndTruncatesNarrowly(t *testing.T) {
	t.Run("right-aligned shortcuts share one right edge", func(t *testing.T) {
		d := testPalette()
		plain := ansi.Strip(d.View())
		var rightEdges []int
		for _, want := range []struct {
			title    string
			shortcut string
		}{
			{"Search Jenkins", "ctrl+p"},
			{"My Runs", "m"},
			{"Change Theme", "ctrl+t"},
		} {
			line := findLineContaining(plain, want.title)
			if line == "" {
				t.Fatalf("missing row %q:\n%s", want.title, plain)
			}
			idx := strings.LastIndex(line, want.shortcut)
			if idx < 0 {
				t.Fatalf("row %q missing shortcut %q:\n%s", want.title, want.shortcut, line)
			}
			prefixW := ansi.StringWidth(line[:idx])
			endCol := prefixW + ansi.StringWidth(want.shortcut)
			rightEdges = append(rightEdges, endCol)
		}
		if rightEdges[0] != rightEdges[1] || rightEdges[1] != rightEdges[2] {
			t.Fatalf("shortcuts do not share a right edge: %v\n%s", rightEdges, plain)
		}
	})

	t.Run("narrow terminal prioritizes title and truncates without breaking frame", func(t *testing.T) {
		d := testPalette()
		_, _ = d.Update(tea.WindowSizeMsg{Width: 22, Height: 30})
		plain := ansi.Strip(d.View())
		lines := strings.Split(plain, "\n")
		outerW := ansi.StringWidth(lines[0])
		if outerW > 22 {
			t.Fatalf("dialog width %d exceeds terminal width 22:\n%s", outerW, plain)
		}
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != outerW {
				t.Fatalf("line %d width = %d, want uniform %d:\n%s", i, got, outerW, plain)
			}
		}
		// "Search Jenkins" (14) cannot fit with "ctrl+p" (6) inside 12 content cells;
		// title takes priority and truncates with ellipsis while omitting shortcut.
		searchLine := findLineContaining(plain, "Search")
		if searchLine == "" || !strings.Contains(searchLine, "…") || strings.Contains(searchLine, "ctrl+p") {
			t.Fatalf("expected truncated title without shortcut on narrow row, got %q\n%s", searchLine, plain)
		}
		// Shorter row "My Runs" + "m" still fits and keeps its shortcut.
		myRunsLine := findLineContaining(plain, "My Runs")
		if myRunsLine == "" || !strings.Contains(myRunsLine, "m") {
			t.Fatalf("expected short row to keep shortcut, got %q\n%s", myRunsLine, plain)
		}
	})
}

func TestPaletteKeepsTransparentCanvasExceptSelectedRow(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	d := testPalette()
	_ = d.Init()
	t.Cleanup(func() { _ = d.CleanUp() })

	assertOnlySelectedRowHasBg := func(label string) {
		t.Helper()
		bgLines := 0
		for _, line := range strings.Split(d.View(), "\n") {
			if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
				bgLines++
			}
		}
		if bgLines != 1 {
			t.Fatalf("%s: expected only the 1 selected row to paint a background SGR, got %d:\n%q", label, bgLines, d.View())
		}
	}

	assertOnlySelectedRowHasBg("focused")

	_, _ = d.Update(tea.PasteMsg{Content: "zzzzz"})
	if view := d.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty focused palette painted a background SGR instead of staying transparent:\n%q", view)
	}

	_ = d.CleanUp()
	if view := d.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty blurred palette painted a background SGR instead of staying transparent:\n%q", view)
	}
}

func findLineContaining(s, substr string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

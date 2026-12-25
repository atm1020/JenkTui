package artifactselector

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func testKeyMapConfig() context.ArtifactSelectorDialogKeyMapConfig {
	return context.ArtifactSelectorDialogKeyMapConfig{
		Up:          context.KeyBinding{"up", "k"},
		Down:        context.KeyBinding{"down", "j"},
		Toggle:      context.KeyBinding{"space"},
		Download:    context.KeyBinding{"enter"},
		DownloadAll: context.KeyBinding{"a"},
		Close:       context.KeyBinding{"esc", "ctrl+c"},
	}
}

func testArtifacts(names ...string) []gojenkins.Artifact {
	artifacts := make([]gojenkins.Artifact, len(names))
	for i, name := range names {
		artifacts[i].FileName = name
	}
	return artifacts
}

func keyRune(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

func TestDialogRendersInFramedDialogShell(t *testing.T) {
	d := New(
		testArtifacts("app.jar", "coverage.csv", "report.html"),
		90,
		24,
		nil,
		testKeyMapConfig(),
	)

	plain := ansi.Strip(d.View())
	for _, want := range []string{
		"╭─ Download artifacts",
		"0 of 3 selected",
		"▸ [ ] app.jar",
		"  [ ] coverage.csv",
		"space toggle",
		"enter selected",
		"a all",
		"esc,ctrl+c close",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("framed artifact selector missing %q:\n%s", want, plain)
		}
	}

	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	updated := ansi.Strip(d.View())
	if !strings.Contains(updated, "1 of 3 selected") || !strings.Contains(updated, "▸ [x] app.jar") {
		t.Fatalf("expected updated count and checked row:\n%s", updated)
	}
}

func TestDialogDownloadsOnlyCheckedArtifacts(t *testing.T) {
	var downloaded []gojenkins.Artifact
	d := New(
		testArtifacts("one.zip", "two.zip", "three.zip"),
		80,
		24,
		func(artifacts []gojenkins.Artifact) tea.Cmd {
			downloaded = append([]gojenkins.Artifact(nil), artifacts...)
			return nil
		},
		testKeyMapConfig(),
	)

	_, _ = d.Update(keyRune('j'))
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if cmd == nil {
		t.Fatal("downloading a checked artifact returned no command")
	}
	if len(downloaded) != 1 || downloaded[0].FileName != "two.zip" {
		t.Fatalf("downloaded artifacts = %#v, want only two.zip", downloaded)
	}
	if msg := cmd(); msg != (util.CloseDialogMsg{}) {
		t.Fatalf("submit command produced %T, want CloseDialogMsg", msg)
	}
}

func TestDialogDownloadAllShortcutDownloadsEveryArtifact(t *testing.T) {
	var downloaded []gojenkins.Artifact
	d := New(
		testArtifacts("one.zip", "two.zip", "three.zip"),
		80,
		24,
		func(artifacts []gojenkins.Artifact) tea.Cmd {
			downloaded = append([]gojenkins.Artifact(nil), artifacts...)
			return nil
		},
		testKeyMapConfig(),
	)

	_, cmd := d.Update(keyRune('a'))

	if cmd == nil {
		t.Fatal("download-all shortcut returned no command")
	}
	if len(downloaded) != 3 {
		t.Fatalf("downloaded %d artifacts, want all 3", len(downloaded))
	}
}

func TestDialogRequiresAtLeastOneCheckedArtifact(t *testing.T) {
	called := false
	d := New(
		testArtifacts("one.zip", "two.zip"),
		80,
		24,
		func([]gojenkins.Artifact) tea.Cmd {
			called = true
			return nil
		},
		testKeyMapConfig(),
	)

	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if called {
		t.Fatal("download callback ran with no checked artifacts")
	}
	if cmd == nil {
		t.Fatal("empty selection returned no feedback command")
	}
	msg, ok := cmd().(util.FooterNotiMsg)
	if !ok || msg.Type != util.NotiWarning {
		t.Fatalf("empty selection feedback = %#v, want warning", msg)
	}
	if got := ansi.Strip(d.View()); !strings.Contains(got, "Select at least one artifact") {
		t.Fatalf("dialog does not show selection error: %q", got)
	}

	// Toggling an artifact clears the validation warning banner.
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if got := ansi.Strip(d.View()); strings.Contains(got, "Select at least one artifact") {
		t.Fatalf("toggling an artifact should clear the warning banner:\n%s", got)
	}
}

func TestDialogEmptyState(t *testing.T) {
	d := New(nil, 80, 24, nil, testKeyMapConfig())
	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "╭─ Download artifacts") {
		t.Fatalf("empty dialog missing frame title:\n%s", plain)
	}
	if !strings.Contains(plain, "No artifacts available") {
		t.Fatalf("empty dialog missing empty-state message:\n%s", plain)
	}
	if strings.Contains(plain, "of 0 selected") {
		t.Fatalf("empty dialog should omit selection count subtitle:\n%s", plain)
	}
}

func TestDialogRendersCheckboxesAndScrollsWithCursor(t *testing.T) {
	d := New(
		testArtifacts("one.zip", "two.zip", "three.zip", "four.zip", "five.zip", "six.zip", "seven.zip"),
		56,
		11,
		nil,
		testKeyMapConfig(),
	)

	initial := ansi.Strip(d.View())
	if !strings.Contains(initial, "[ ] one.zip") {
		t.Fatalf("dialog does not render an unchecked artifact:\n%s", initial)
	}
	if !strings.Contains(initial, "1-4/7") {
		t.Fatalf("dialog does not render bottom-right scroll range:\n%s", initial)
	}

	for range 6 {
		_, _ = d.Update(keyRune('j'))
	}
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	view := ansi.Strip(d.View())
	if !strings.Contains(view, "[x] seven.zip") {
		t.Fatalf("dialog did not scroll to and check the last artifact:\n%s", view)
	}
	if strings.Contains(view, "one.zip") {
		t.Fatalf("off-screen first artifact is still rendered:\n%s", view)
	}
	if !strings.Contains(view, "4-7/7") {
		t.Fatalf("expected updated bottom-right scroll range 4-7/7:\n%s", view)
	}
}

func TestDialogDimensionsStayInsideSmallWindowAndKeepUniformFrameWidth(t *testing.T) {
	longName := "build/reports/very-long-service-artifact-name-v1.2.3-linux-amd64.tar.gz"
	for _, tc := range []struct {
		width  int
		height int
	}{
		{20, 8},
		{28, 10},
		{44, 12},
		{100, 24},
	} {
		d := New(testArtifacts(longName, "second.zip"), tc.width, tc.height, nil, testKeyMapConfig())
		dialogWidth, dialogHeight := d.Dimensions()
		if dialogWidth > tc.width || dialogHeight > dialogshell.MaxOverlayHeight(tc.height) {
			t.Fatalf("%dx%d: dialog dimensions = %dx%d, exceed bounds %dx%d",
				tc.width, tc.height, dialogWidth, dialogHeight, tc.width, dialogshell.MaxOverlayHeight(tc.height))
		}
		plain := ansi.Strip(d.View())
		lines := strings.Split(plain, "\n")
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != dialogWidth {
				t.Fatalf("%dx%d: line %d width = %d, want %d:\n%s", tc.width, tc.height, i, got, dialogWidth, plain)
			}
		}
		if got := lipgloss.Width(d.View()); got != dialogWidth {
			t.Fatalf("reported width = %d, rendered width = %d", dialogWidth, got)
		}
	}
}

func TestDialogKeepsTransparentCanvasExceptCursorRow(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	d := New(testArtifacts("one.zip", "two.zip", "three.zip"), 100, 24, nil, testKeyMapConfig())
	bgLines := 0
	for line := range strings.SplitSeq(d.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	if bgLines != 1 {
		t.Fatalf("expected only the 1 cursor row to paint a background SGR, got %d:\n%q", bgLines, d.View())
	}

	// Trigger warning banner and verify transparency still holds.
	_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	bgLines = 0
	for line := range strings.SplitSeq(d.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	if bgLines != 1 {
		t.Fatalf("with warning banner: expected only 1 cursor row with background SGR, got %d:\n%q", bgLines, d.View())
	}

	empty := New(nil, 100, 24, nil, testKeyMapConfig())
	if view := empty.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty artifact selector painted background SGR instead of staying transparent:\n%q", view)
	}
}

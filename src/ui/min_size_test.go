package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func newSizedTestApp(t *testing.T, width, height int) *App {
	t.Helper()
	a := buildNavigationApp(t)
	a.header = header.NewModel()
	a.footer = footer.NewModel(a.ctx, "user")
	_, _ = a.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return a
}

func flattenWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func TestMinTerminalSizeGuardBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		width     int
		height    int
		wantGuard bool
	}{
		{"exact minimum 80x24", styles.MinTerminalWidth, styles.MinTerminalHeight, false},
		{"above minimum 120x35", 120, 35, false},
		{"one column short 79x24", styles.MinTerminalWidth - 1, styles.MinTerminalHeight, true},
		{"one row short 80x23", styles.MinTerminalWidth, styles.MinTerminalHeight - 1, true},
		{"narrow 48x20", 48, 20, true},
		{"tiny 20x20", 20, 20, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newSizedTestApp(t, tc.width, tc.height)
			view := a.View()
			if !view.AltScreen {
				t.Fatalf("expected AltScreen=true")
			}
			if view.BackgroundColor == nil {
				t.Fatalf("expected OSC 11 BackgroundColor to be preserved")
			}
			plain := ansi.Strip(view.Content)
			normalized := flattenWhitespace(plain)
			wantMsg := fmt.Sprintf(
				"Terminal too small: need at least %dx%d, have %dx%d. Resize to continue.",
				styles.MinTerminalWidth, styles.MinTerminalHeight, tc.width, tc.height,
			)
			hasGuard := strings.Contains(normalized, wantMsg)
			if tc.wantGuard && !hasGuard {
				t.Fatalf("expected guard message %q in view:\n%s", wantMsg, plain)
			}
			if !tc.wantGuard && strings.Contains(normalized, "Terminal too small:") {
				t.Fatalf("did not expect guard screen at %dx%d:\n%s", tc.width, tc.height, plain)
			}
			if tc.wantGuard {
				if strings.Contains(plain, "home") || strings.Contains(plain, "? help") {
					t.Fatalf("expected no chrome/page content on guard screen:\n%s", plain)
				}
				if lines := strings.Split(plain, "\n"); len(lines) > tc.height {
					t.Fatalf("guard screen exceeded terminal height: %d > %d", len(lines), tc.height)
				}
			}
		})
	}
}

func TestMinTerminalSizeGuardUsesThemeWithoutBackgroundPaint(t *testing.T) {
	a := newSizedTestApp(t, 79, 24)
	view := a.View()
	if view.BackgroundColor != styles.GetTheme().BgBase {
		t.Fatalf("expected BackgroundColor to match theme BgBase")
	}
	if strings.Contains(view.Content, "[48;") || strings.Contains(view.Content, ";48;") {
		t.Fatalf("expected guard screen to emit no SGR 48 background escapes, got:\n%q", view.Content)
	}
}

func TestMinTerminalSizeGuardAllowsOnlyQuitAndCtrlC(t *testing.T) {
	a := newSizedTestApp(t, 79, 24)

	blocked := []tea.KeyPressMsg{
		{Code: 'P', Text: "P"},
		{Code: '?', Text: "?"},
		{Code: 'b', Text: "b"},
		{Code: 'f', Text: "f"},
		{Code: 't', Mod: tea.ModCtrl},
		{Code: 'k', Mod: tea.ModCtrl},
		{Code: 'r', Mod: tea.ModCtrl},
		{Code: tea.KeyEnter},
		{Code: tea.KeyEscape},
	}
	for _, msg := range blocked {
		_, cmd := a.Update(msg)
		if cmd != nil {
			t.Fatalf("expected key %q to be ignored while too small, got cmd", msg.String())
		}
		if a.dialog != nil {
			t.Fatalf("expected key %q not to open a dialog while too small", msg.String())
		}
	}

	// Custom quit key still works.
	a.keyMap.Quit = key.NewBinding(key.WithKeys("q"))
	_, cmd := a.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatalf("expected configured Quit key to emit quit cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg from configured Quit key")
	}

	// Ctrl+C always quits even when Quit is remapped.
	a2 := newSizedTestApp(t, 79, 24)
	a2.keyMap.Quit = key.NewBinding(key.WithKeys("q"))
	_, cmd = a2.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatalf("expected Ctrl+C to emit quit cmd even when Quit is remapped")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg from Ctrl+C")
	}
}

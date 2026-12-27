package ui

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/notification"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/themeselector"
	"github.com/atm1020/jenktui/src/ui/components/folder"
	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/atm1020/jenktui/src/ui/components/job"
	"github.com/atm1020/jenktui/src/ui/components/myruns"
	"github.com/atm1020/jenktui/src/ui/components/scriptview"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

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

type countingNotifier struct {
	calls atomic.Int32
}

func (n *countingNotifier) Send(string, string, notification.Options) error {
	n.calls.Add(1)
	return nil
}

func TestMinTerminalSizeStartupAndRecovery(t *testing.T) {
	a := newSizedTestApp(t, 48, 20)
	initialID := a.router.CurrentView().ID()

	plain := flattenWhitespace(ansi.Strip(a.View().Content))
	if !strings.Contains(plain, "Terminal too small: need at least 80x24, have 48x20. Resize to continue.") {
		t.Fatalf("expected startup guard message at 48x20, got:\n%s", plain)
	}

	_, _ = a.Update(tea.WindowSizeMsg{Width: styles.MinTerminalWidth, Height: styles.MinTerminalHeight})
	if a.tooSmall {
		t.Fatalf("expected tooSmall=false after resize to 80x24")
	}
	if a.wWidth != styles.MinTerminalWidth || a.maxHeight != styles.MinTerminalHeight {
		t.Fatalf("expected dimensions restored to 80x24, got wWidth=%d maxHeight=%d", a.wWidth, a.maxHeight)
	}
	if gotID := a.router.CurrentView().ID(); gotID != initialID {
		t.Fatalf("expected active view %q preserved across resize recovery, got %q", initialID, gotID)
	}
	recovered := ansi.Strip(a.View().Content)
	if strings.Contains(recovered, "Terminal too small:") {
		t.Fatalf("expected guard cleared after resize to 80x24:\n%s", recovered)
	}
}

func TestMinTerminalSizeGuardAcrossRouterStates(t *testing.T) {
	const (
		jobURL    = "http://jenkins.test/job/team/job/sample/"
		folderURL = "http://jenkins.test/job/team/"
	)

	states := []struct {
		name  string
		setup func(*App)
	}{
		{"home", func(*App) {}},
		{"job", func(a *App) {
			a.router.SetInitialView(job.NewModelFromUrl(a.ctx, a.wWidth, a.wHeight, jobURL))
		}},
		{"build", func(a *App) {
			a.router.SetInitialView(build.NewModelFromURL(a.ctx, jobURL, "42", a.wWidth, a.wHeight))
		}},
		{"log", func(a *App) {
			a.router.SetInitialView(build.NewModelForLogFromURL(a.ctx, jobURL, "42", a.wWidth, a.wHeight))
		}},
		{"folder", func(a *App) {
			a.router.SetInitialView(folder.NewModel(a.ctx, a.wWidth, a.wHeight, jobref.Target{URL: folderURL, Name: "team"}, nil))
		}},
		{"myruns", func(a *App) {
			a.router.SetInitialView(myruns.NewModel(a.ctx, a.wWidth, a.wHeight))
		}},
		{"scriptview", func(a *App) {
			a.router.SetInitialView(scriptview.NewModelFromURL(a.ctx, a.wWidth, a.wHeight, jobURL, "42"))
		}},
	}

	for _, st := range states {
		t.Run(st.name, func(t *testing.T) {
			a := newSizedTestApp(t, 120, 35)
			st.setup(a)
			wantID := a.router.CurrentView().ID()
			wantW, wantH := a.wWidth, a.wHeight

			// Shrink below minimum: one column short.
			_, cmd := a.Update(tea.WindowSizeMsg{Width: 79, Height: 35})
			if cmd != nil {
				t.Fatalf("expected nil cmd on resize below min width in %s", st.name)
			}
			if a.wWidth != wantW || a.wHeight != wantH {
				t.Fatalf("expected child dimensions untouched while guarded in %s", st.name)
			}
			plain := flattenWhitespace(ansi.Strip(a.View().Content))
			if !strings.Contains(plain, "Terminal too small: need at least 80x24, have 79x35. Resize to continue.") {
				t.Fatalf("expected guard in %s at 79x35, got:\n%s", st.name, plain)
			}

			// Non-quit key is ignored.
			_, keyCmd := a.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
			if keyCmd != nil {
				t.Fatalf("expected key ignored while guarded in %s", st.name)
			}

			// Shrink below minimum: one row short.
			_, cmd = a.Update(tea.WindowSizeMsg{Width: 120, Height: 23})
			if cmd != nil {
				t.Fatalf("expected nil cmd on resize below min height in %s", st.name)
			}
			plain = flattenWhitespace(ansi.Strip(a.View().Content))
			if !strings.Contains(plain, "Terminal too small: need at least 80x24, have 120x23. Resize to continue.") {
				t.Fatalf("expected guard in %s at 120x23, got:\n%s", st.name, plain)
			}

			// Recover to 120x35: exact view remains active.
			_, _ = a.Update(tea.WindowSizeMsg{Width: 120, Height: 35})
			if a.tooSmall {
				t.Fatalf("expected recovery in %s at 120x35", st.name)
			}
			if gotID := a.router.CurrentView().ID(); gotID != wantID {
				t.Fatalf("expected view ID %q preserved in %s, got %q", wantID, st.name, gotID)
			}
			if strings.Contains(ansi.Strip(a.View().Content), "Terminal too small:") {
				t.Fatalf("expected guard cleared in %s at 120x35", st.name)
			}
		})
	}
}

func TestMinTerminalSizeGuardWithDialogsOpen(t *testing.T) {
	cases := []struct {
		name      string
		open      func(t *testing.T, a *App)
		wantTitle string
	}{
		{
			name: "command palette",
			open: func(t *testing.T, a *App) {
				_, _ = a.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
			},
			wantTitle: "Command Palette",
		},
		{
			name: "theme selector",
			open: func(t *testing.T, a *App) {
				dlg := themeselector.NewThemeSelectorDialog(a.ctx, a.wWidth, a.wHeight, styles.GetCurrentThemeType())
				_, _ = a.Update(util.OpenDialogMsg{Dialog: dlg})
			},
			wantTitle: "Select Theme",
		},
		{
			name: "error dialog",
			open: func(t *testing.T, a *App) {
				_, _ = a.Update(util.ErrorMsg{Title: "Boom", Error: errors.New("something failed")})
			},
			wantTitle: "Boom",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newSizedTestApp(t, 120, 35)
			tc.open(t, a)
			if a.dialog == nil {
				t.Fatalf("expected dialog %q to be open", tc.name)
			}
			wantDialog := a.dialog

			_, cmd := a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
			if cmd != nil {
				t.Fatalf("expected nil cmd on resize below minimum with %s open", tc.name)
			}
			guarded := flattenWhitespace(ansi.Strip(a.View().Content))
			if !strings.Contains(guarded, "Terminal too small: need at least 80x24, have 79x24. Resize to continue.") {
				t.Fatalf("expected guard message with %s open, got:\n%s", tc.name, guarded)
			}
			if strings.Contains(guarded, tc.wantTitle) {
				t.Fatalf("expected dialog %q hidden behind guard, got:\n%s", tc.wantTitle, guarded)
			}

			// Dialog navigation and dismissal keys must be ignored while guarded.
			for _, msg := range []tea.KeyPressMsg{
				{Code: 'j', Text: "j"},
				{Code: tea.KeyEnter},
				{Code: tea.KeyEscape},
			} {
				_, keyCmd := a.Update(msg)
				if keyCmd != nil {
					t.Fatalf("expected key %q ignored with %s open while guarded", msg.String(), tc.name)
				}
				if a.dialog != wantDialog {
					t.Fatalf("expected dialog %q preserved while guarded", tc.name)
				}
			}

			// Growing back restores the exact dialog.
			_, _ = a.Update(tea.WindowSizeMsg{Width: 120, Height: 35})
			if a.dialog != wantDialog {
				t.Fatalf("expected dialog %q preserved after recovery", tc.name)
			}
			recovered := ansi.Strip(a.View().Content)
			if !strings.Contains(recovered, tc.wantTitle) {
				t.Fatalf("expected dialog %q visible after recovery:\n%s", tc.wantTitle, recovered)
			}

			// Ctrl+C still quits even with a dialog open while too small.
			_, _ = a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
			_, quitCmd := a.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			if quitCmd == nil {
				t.Fatalf("expected Ctrl+C to quit with %s open while guarded", tc.name)
			}
			if _, ok := quitCmd().(tea.QuitMsg); !ok {
				t.Fatalf("expected tea.QuitMsg from Ctrl+C with %s open while guarded", tc.name)
			}
		})
	}
}

func TestMinTerminalSizeGuardNoNotificationOrPollingSideEffects(t *testing.T) {
	a := newSizedTestApp(t, 120, 35)
	notifier := &countingNotifier{}
	a.desktopNotifier = notifier
	a.ctx.Config.Notification.DesktopEnabled = true

	// Shrinking below min emits no command and no notification.
	_, cmd := a.Update(tea.WindowSizeMsg{Width: 79, Height: 24})
	if cmd != nil {
		t.Fatalf("expected nil cmd on shrink below minimum")
	}
	_, cmd = a.Update(tea.WindowSizeMsg{Width: 80, Height: 23})
	if cmd != nil {
		t.Fatalf("expected nil cmd on second shrink below minimum")
	}
	_, cmd = a.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if cmd != nil {
		t.Fatalf("expected nil cmd on refresh key while guarded")
	}
	if got := notifier.calls.Load(); got != 0 {
		t.Fatalf("expected 0 desktop notifications while guarding, got %d", got)
	}
}

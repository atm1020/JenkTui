package confirm

import (
	"regexp"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// buttonRowGaps returns the rendered button line's distance from the left and
// right inner edges of the dialog, with styling stripped. Both buttons must
// share that one line.
func buttonRowGaps(t *testing.T, view string) (left, right int) {
	t.Helper()
	for _, line := range strings.Split(ansi.ReplaceAllString(view, ""), "\n") {
		if !strings.Contains(line, "Yes") {
			continue
		}
		if !strings.Contains(line, "No") {
			t.Fatalf("buttons were split across lines:\n%s", ansi.ReplaceAllString(view, ""))
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(line, "│"), "│")
		return len(inner) - len(strings.TrimLeft(inner, " ")),
			len(inner) - len(strings.TrimRight(inner, " "))
	}
	t.Fatalf("no button row in:\n%s", ansi.ReplaceAllString(view, ""))
	return 0, 0
}

// The buttons belong against the dialog's right edge at every size. Laying them
// out on the question's width instead left them stranded mid-box whenever the
// dialog was wider than its question (every reserved-width trigger dialog), and
// wrapped them onto separate lines whenever the question was shorter than the
// row (any brief confirmation).
func TestButtonsHugTheRightEdgeRegardlessOfQuestionAndWidth(t *testing.T) {
	keymap := context.ConfirmDialogKeyMapConfig{Close: context.KeyBinding{"esc"}}
	questions := map[string]string{
		"shorter than the button row": "Delete?",
		"typical":                     "Are you sure you want to trigger a new build for post-fail?",
		"wider than the dialog":       strings.Repeat("a very long confirmation question ", 6) + "?",
	}

	var want int
	for _, windowWidth := range []int{60, 100, 160} {
		for name, question := range questions {
			dialog := NewConfirmDialog(question, nil, nil, keymap)
			dialog.SetWindowWidth(windowWidth)

			left, right := buttonRowGaps(t, dialog.View())
			if left <= right {
				t.Errorf("window %d, %s: buttons are not right-aligned (left gap %d, right gap %d)",
					windowWidth, name, left, right)
			}
			// The gap to the right edge is the dialog's own padding, so it must
			// not grow with the window or shrink with the question.
			if want == 0 {
				want = right
			}
			if right != want {
				t.Errorf("window %d, %s: right gap = %d, want %d everywhere",
					windowWidth, name, right, want)
			}
		}
	}
}

// A confirmation is sized by its question, not by the window. Putting it on the
// shared list-dialog width left a one-line question stranded in a box twice the
// width it needed.
func TestConfirmWidthTracksTheQuestionNotTheWindow(t *testing.T) {
	keymap := context.ConfirmDialogKeyMapConfig{Close: context.KeyBinding{"esc"}}
	question := "Are you sure you want to trigger a new build for post-fail?"

	var want int
	for _, windowWidth := range []int{100, 160, 220} {
		dialog := NewConfirmDialog(question, nil, nil, keymap)
		dialog.SetWindowWidth(windowWidth)
		got := lipgloss.Width(dialog.View())
		if want == 0 {
			want = got
		}
		if got != want {
			t.Errorf("window %d: width = %d, want %d — the question did not change", windowWidth, got, want)
		}
		if got > lipgloss.Width(question)+16 {
			t.Errorf("window %d: width %d dwarfs its %d-cell question", windowWidth, got, lipgloss.Width(question))
		}
	}
}

func TestConfirmDialogUsesFramedShellAndConfiguredHints(t *testing.T) {
	conf := context.ConfirmDialogKeyMapConfig{
		LeftRight: context.KeyBinding{"a", "d"},
		Confirm:   context.KeyBinding{"enter"},
		Yes:       context.KeyBinding{"o"},
		No:        context.KeyBinding{"x"},
		Tab:       context.KeyBinding{"tab"},
		Close:     context.KeyBinding{"q"},
	}
	dialog := NewConfirmDialog("Are you sure you want to trigger a new build for demo?", nil, nil, conf)
	dialog.SetWindowWidth(120)

	plain := ansi.ReplaceAllString(dialog.View(), "")
	lines := strings.Split(plain, "\n")
	if len(lines) < 5 {
		t.Fatalf("unexpected short dialog:\n%s", plain)
	}
	if !strings.HasPrefix(lines[0], "╭") || !strings.Contains(lines[0], "Confirm") || !strings.HasSuffix(lines[0], "╮") {
		t.Fatalf("top border missing framed Confirm title: %q", lines[0])
	}
	footerRow := lines[len(lines)-2]
	for _, want := range []string{"o yes", "x no", "enter confirm", "q cancel"} {
		if !strings.Contains(footerRow, want) {
			t.Errorf("footer row %q missing configured hint %q", footerRow, want)
		}
	}
	if !strings.HasPrefix(lines[len(lines)-1], "╰") || !strings.HasSuffix(lines[len(lines)-1], "╯") {
		t.Fatalf("bottom border missing rounded corners: %q", lines[len(lines)-1])
	}

	// Default config binds Confirm to {"enter", " "}; verify space is rendered as "space" instead of a dangling comma.
	defaultDialog := NewConfirmDialog("Are you sure you want to trigger a new build for mobile-app?", nil, nil, config.GetDefaultConfig().KeyMapConfig.Dialog.Confirm)
	defaultDialog.SetWindowWidth(120)
	defaultPlain := ansi.ReplaceAllString(defaultDialog.View(), "")
	if !strings.Contains(defaultPlain, "enter/space confirm") || strings.Contains(defaultPlain, "enter,") {
		t.Fatalf("default confirm hint rendered poorly:\n%s", defaultPlain)
	}
}

func TestConfirmDefaultsToNoAndTogglesVisualFocus(t *testing.T) {
	type confirmedMsg struct{}
	type cancelledMsg struct{}

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Confirm
	dialog := NewConfirmDialog(
		"Cancel build #42?",
		util.CmdHandler(confirmedMsg{}),
		util.CmdHandler(cancelledMsg{}),
		conf,
	)
	dialog.SetWindowWidth(100)

	initialView := dialog.View()

	// Default selection must be No (safe default).
	_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !batchContains[cancelledMsg](cmd) || batchContains[confirmedMsg](cmd) {
		t.Fatal("default Enter must cancel, not confirm")
	}
	if !batchContainsCloseFor(cmd, dialog) {
		t.Fatal("Enter must close this specific confirm dialog")
	}

	// Toggling focus to Yes must visually change the rendered buttons and submit onConfirm.
	_, _ = dialog.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	focusedYesView := dialog.View()
	if focusedYesView == initialView {
		t.Fatal("toggling selection from No to Yes did not change rendered button focus")
	}
	_, cmd = dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !batchContains[confirmedMsg](cmd) || batchContains[cancelledMsg](cmd) {
		t.Fatal("Enter after toggling to Yes must confirm")
	}
}

func TestConfirmHonorsCustomConfiguredBindings(t *testing.T) {
	type confirmedMsg struct{}
	type cancelledMsg struct{}

	conf := context.ConfirmDialogKeyMapConfig{
		LeftRight: context.KeyBinding{"a", "d"},
		Confirm:   context.KeyBinding{"enter"},
		Yes:       context.KeyBinding{"o"},
		No:        context.KeyBinding{"x"},
		Tab:       context.KeyBinding{"tab"},
		Close:     context.KeyBinding{"q"},
	}

	dialog := NewConfirmDialog("Proceed?", util.CmdHandler(confirmedMsg{}), util.CmdHandler(cancelledMsg{}), conf)
	_, cmd := dialog.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd != nil {
		t.Fatal("default 'y' must not trigger when Yes is bound to 'o'")
	}
	_, cmd = dialog.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if !batchContains[confirmedMsg](cmd) {
		t.Fatal("configured Yes binding 'o' did not confirm")
	}

	dialog2 := NewConfirmDialog("Proceed?", util.CmdHandler(confirmedMsg{}), util.CmdHandler(cancelledMsg{}), conf)
	_, cmd = dialog2.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if !batchContains[cancelledMsg](cmd) || !batchContains[util.CloseDialogMsg](cmd) {
		t.Fatal("configured Close binding 'q' did not cancel and close")
	}
}

// Regression test for F001: resizing to a short terminal with a long job name
// must keep the Yes/No buttons and focus state visible while allowing the user
// to scroll to the rest of the question.
func TestConfirmPreservesButtonsAndScrollsLongQuestionAfterResize(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Confirm
	longQuestion := "Are you sure you want to trigger a new build for " +
		strings.Repeat("very-long-nested-folder-service-name/", 6) +
		"tail-end-marker?"

	dialog := NewConfirmDialog(longQuestion, nil, nil, conf)
	_, _ = dialog.Update(tea.WindowSizeMsg{Width: 60, Height: 10})

	initialView := dialog.View()
	initialPlain := ansi.ReplaceAllString(initialView, "")

	// Buttons must stay on one right-aligned row even after shrinking height.
	left, right := buttonRowGaps(t, initialView)
	if left <= right {
		t.Fatalf("buttons are not right-aligned after resize (left=%d, right=%d):\n%s", left, right, initialPlain)
	}

	// Visual focus toggling must remain observable on the visible buttons.
	_, _ = dialog.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	toggledView := dialog.View()
	if toggledView == initialView {
		t.Fatal("toggling selection after short resize did not update visible button focus")
	}
	_, _ = dialog.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})

	// Long question overflows vertically: bottom border shows scroll range and
	// scrolling reveals the tail of the question while keeping buttons pinned.
	if strings.Contains(initialPlain, "tail-end-marker?") {
		t.Fatalf("expected long question to overflow on 60x10 terminal:\n%s", initialPlain)
	}
	lines := strings.Split(initialPlain, "\n")
	if !strings.Contains(lines[len(lines)-1], "/") {
		t.Fatalf("missing scroll readout in bottom border:\n%s", initialPlain)
	}

	_, _ = dialog.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	scrolledView := dialog.View()
	scrolledPlain := ansi.ReplaceAllString(scrolledView, "")
	if !strings.Contains(scrolledPlain, "tail-end-marker?") {
		t.Fatalf("scrolling did not reveal overflow tail of question:\n%s", scrolledPlain)
	}
	_, _ = buttonRowGaps(t, scrolledView)
}

func TestConfirmDialogKeepsTransparentCanvasExceptButtons(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Confirm
	dialog := NewConfirmDialog("Are you sure you want to trigger a new build for mobile-app?", nil, nil, conf)
	dialog.SetWindowWidth(120)

	bgLines := 0
	for _, line := range strings.Split(dialog.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
			plain := ansi.ReplaceAllString(line, "")
			if !strings.Contains(plain, "Yes") || !strings.Contains(plain, "No") {
				t.Fatalf("non-button confirm row painted a background SGR: %q", line)
			}
		}
	}
	if bgLines != 1 {
		t.Fatalf("expected only the 1 button row to paint a background SGR, got %d:\n%q", bgLines, dialog.View())
	}
}

func batchContainsCloseFor(cmd tea.Cmd, want util.JenkTuiDialogModel) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if closeMsg, ok := msg.(util.CloseDialogMsg); ok {
		return closeMsg.Dialog == want
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			if batchContainsCloseFor(sub, want) {
				return true
			}
		}
	}
	return false
}

func batchContains[T any](cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	msg := cmd()
	if _, ok := msg.(T); ok {
		return true
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			if batchContains[T](sub) {
				return true
			}
		}
	}
	return false
}

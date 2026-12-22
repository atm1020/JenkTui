package serversetup

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

func newTestDialog(t *testing.T, settings Settings) *Dialog {
	t.Helper()
	d := New(t.TempDir(), settings, 100, config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSetup)
	d.SetWindowHeight(30)
	_ = d.Init()
	return d
}

func press(d *Dialog, code rune) tea.Cmd { _, cmd := d.Update(tea.KeyPressMsg{Code: code}); return cmd }

func TestEditFormNeverLoadsStoredToken(t *testing.T) {
	d := newTestDialog(t, Settings{ID: "stable", Name: "Local", URL: "http://localhost", Username: "user"})
	if d.inputs[3].Value() != "" || d.inputs[3].Placeholder != "**.." {
		t.Fatal("edit token must be an empty placeholder")
	}
	d.inputs[3].SetValue("replacement-secret")
	if strings.Contains(d.View(), "replacement-secret") {
		t.Fatal("token rendered in clear text")
	}
	if d.id != "stable" {
		t.Fatal("edit changed server identity")
	}
	_ = d.CleanUp()
	if d.inputs[3].Value() != "" {
		t.Fatal("cleanup retained replacement token")
	}
}

func TestValidationFailureRetainsFormAndAllowsRetry(t *testing.T) {
	d := newTestDialog(t, Settings{})
	d.inputs[0].SetValue("Local")
	d.inputs[3].SetValue("replacement-secret")
	cmd := press(d, tea.KeyEnter)
	if cmd == nil || !d.testing {
		t.Fatal("submit did not start test")
	}
	_, next := d.Update(cmd())
	if next != nil || d.testing || d.saving || d.errorText == "" {
		t.Fatal("invalid form did not show inline error")
	}
	if d.inputs[0].Value() != "Local" || d.inputs[3].Value() != "replacement-secret" {
		t.Fatal("failed test lost entered values")
	}
	if press(d, tea.KeyEnter) == nil {
		t.Fatal("retry not allowed")
	}
	_ = d.CleanUp()
}

func TestCanceledOrStaleValidationCannotSave(t *testing.T) {
	d := newTestDialog(t, Settings{})
	_ = press(d, tea.KeyEnter)
	cancel := press(d, tea.KeyEscape)
	if cancel == nil {
		t.Fatal("cancel ignored")
	}
	if msg, ok := cancel().(CancelMsg); !ok || msg.Dialog != d {
		t.Fatal("cancel did not identify dialog")
	}
	_, cmd := d.Update(verifiedMsg{owner: d})
	if cmd != nil || d.saving {
		t.Fatal("canceled validation started a save")
	}
	other := newTestDialog(t, Settings{})
	other.testing = true
	_, cmd = other.Update(verifiedMsg{owner: d})
	if cmd != nil || other.saving {
		t.Fatal("stale validation started a save")
	}
}

func TestSaveFailureRetainsForm(t *testing.T) {
	d := newTestDialog(t, Settings{})
	d.inputs[0].SetValue("Local")
	d.saving = true
	if press(d, tea.KeyEscape) != nil || d.closed {
		t.Fatal("save must finish before cancel")
	}
	_, cmd := d.Update(savedMsg{owner: d, err: errors.New("Cannot save")})
	if cmd != nil || d.saving || d.errorText != "Cannot save" || d.inputs[0].Value() != "Local" {
		t.Fatal("save failure was not recoverable")
	}
}

func TestAdvancedAndResize(t *testing.T) {
	d := newTestDialog(t, Settings{})
	// Invoke the configured action rather than duplicating control-key encoding.
	_, _ = d.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	if !d.advanced || !strings.Contains(d.View(), "CA certificate") {
		t.Fatal("advanced setting inaccessible")
	}
	_, _ = d.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if width, _ := d.Dimensions(); width > 80 {
		t.Fatalf("dialog too wide: %d", width)
	}
	var _ util.JenkTuiDialogModel = d
}

func TestServerSetupRendersInFramedDialogShell(t *testing.T) {
	t.Run("create mode frame, focus pointer, and footer hints", func(t *testing.T) {
		d := newTestDialog(t, Settings{})
		plain := ansi.Strip(d.View())
		lines := strings.Split(plain, "\n")
		if !strings.HasPrefix(lines[0], "╭─ Set up Jenkins server ") || !strings.HasSuffix(lines[0], "╮") {
			t.Fatalf("unexpected top border: %q", lines[0])
		}
		if strings.TrimSpace(strings.Trim(lines[1], "│")) != "" {
			t.Fatalf("expected top breathing row below top border:\n%s", plain)
		}
		last := lines[len(lines)-1]
		if !strings.HasPrefix(last, "╰") || !strings.HasSuffix(last, "╯") {
			t.Fatalf("unexpected bottom border: %q", last)
		}
		if !strings.Contains(plain, "▸ Name") {
			t.Fatalf("expected active focus pointer on Name field:\n%s", plain)
		}
		if !strings.Contains(plain, "enter test & save") || !strings.Contains(plain, " · ") {
			t.Fatalf("expected dialogshell footer hints:\n%s", plain)
		}

		// Tab advances focus pointer to URL.
		_ = press(d, tea.KeyTab)
		moved := ansi.Strip(d.View())
		if strings.Contains(moved, "▸ Name") || !strings.Contains(moved, "▸ URL") {
			t.Fatalf("expected focus pointer to move to URL after Tab:\n%s", moved)
		}
	})

	t.Run("edit mode title, token guidance placement, and advanced subtitle", func(t *testing.T) {
		d := newTestDialog(t, Settings{ID: "srv-1", Name: "Local", URL: "http://localhost:8080", Username: "admin"})
		_, _ = d.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		plain := ansi.Strip(d.View())
		lines := strings.Split(plain, "\n")
		if !strings.HasPrefix(lines[0], "╭─ Edit Jenkins server ") || !strings.Contains(lines[0], "advanced") {
			t.Fatalf("expected Edit title and advanced subtitle in top border: %q", lines[0])
		}
		tokenIdx := strings.Index(plain, "API token")
		guideIdx := strings.Index(plain, "Leave token unchanged to keep the stored credential.")
		caIdx := strings.Index(plain, "CA certificate (PEM)")
		if tokenIdx < 0 || guideIdx < 0 || caIdx < 0 || tokenIdx >= guideIdx || guideIdx >= caIdx {
			t.Fatalf("expected edit guidance right under API token and before CA certificate:\n%s", plain)
		}
	})
}

func TestServerSetupStatusAndErrorBanners(t *testing.T) {
	d := newTestDialog(t, Settings{Name: "Local", URL: "http://localhost:8080", Username: "admin"})

	// Testing banner.
	d.testing = true
	testingPlain := ansi.Strip(d.View())
	if !strings.Contains(testingPlain, "● Testing connection… (five-second timeout)") {
		t.Fatalf("expected testing banner:\n%s", testingPlain)
	}
	if strings.Contains(testingPlain, "enter test & save") || !strings.Contains(testingPlain, "cancel") {
		t.Fatalf("expected testing footer hints to show only cancel:\n%s", testingPlain)
	}

	// Saving banner.
	d.testing = false
	d.saving = true
	savingPlain := ansi.Strip(d.View())
	if !strings.Contains(savingPlain, "● Saving server…") {
		t.Fatalf("expected saving banner:\n%s", savingPlain)
	}

	// Error banner wraps cleanly inside frame width.
	d.saving = false
	d.errorText = "cannot verify TLS certificate: x509 certificate signed by unknown authority; configure a PEM CA certificate under advanced settings"
	_, _ = d.Update(tea.WindowSizeMsg{Width: 54, Height: 26})
	errPlain := ansi.Strip(d.View())
	if !strings.Contains(errPlain, "× ") || !strings.Contains(errPlain, "unknown authority") {
		t.Fatalf("expected error banner with wrapped message:\n%s", errPlain)
	}
	lines := strings.Split(errPlain, "\n")
	outerW := ansi.StringWidth(lines[0])
	if outerW > 54 {
		t.Fatalf("error dialog width %d exceeds 54", outerW)
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got != outerW {
			t.Fatalf("line %d width=%d, want uniform %d:\n%s", i, got, outerW, errPlain)
		}
	}
}

func TestServerSetupClampsAndWindowsOnShortViewport(t *testing.T) {
	d := newTestDialog(t, Settings{ID: "srv-1", Name: "Local", URL: "http://localhost:8080", Username: "admin"})
	_, _ = d.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	d.errorText = "authentication failed; check username and API token"

	// Compact fit on standard 24-row terminal with all 5 fields + error banner.
	_, _ = d.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	w, h := d.Dimensions()
	if w > 80 || h > dialogshell.MaxOverlayHeight(24) {
		t.Fatalf("24-row dialog %dx%d exceeds overlay bounds 80x%d", w, h, dialogshell.MaxOverlayHeight(24))
	}
	plain24 := ansi.Strip(d.View())
	if !strings.Contains(plain24, "CA certificate (PEM)") || !strings.Contains(plain24, "authentication failed") {
		t.Fatalf("expected all 5 fields and error banner on 24-row terminal:\n%s", plain24)
	}

	// Very short terminal windows fields around focus while keeping error pinned.
	_, _ = d.Update(tea.WindowSizeMsg{Width: 64, Height: 14})
	// Tab to the 5th field (CA certificate).
	for range 4 {
		_ = press(d, tea.KeyTab)
	}
	w, h = d.Dimensions()
	if w > 64 || h > dialogshell.MaxOverlayHeight(14) {
		t.Fatalf("14-row dialog %dx%d exceeds overlay bounds 64x%d", w, h, dialogshell.MaxOverlayHeight(14))
	}
	shortPlain := ansi.Strip(d.View())
	if !strings.Contains(shortPlain, "▸ CA certificate (PEM)") {
		t.Fatalf("expected focused CA field visible in short viewport:\n%s", shortPlain)
	}
	if !strings.Contains(shortPlain, "authentication failed") {
		t.Fatalf("expected pinned error banner visible in short viewport:\n%s", shortPlain)
	}
	if !strings.Contains(shortPlain, "/5") {
		t.Fatalf("expected bottom-right field window range in short viewport:\n%s", shortPlain)
	}
}

func TestServerSetupKeepsTransparentCanvas(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	d := newTestDialog(t, Settings{ID: "srv-1", Name: "Local", URL: "http://localhost:8080", Username: "admin"})
	t.Cleanup(func() { _ = d.CleanUp() })

	assertNoBg := func(label string) {
		t.Helper()
		view := d.View()
		if strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
			t.Fatalf("%s: expected transparent OSC 11 canvas with no background SGR:\n%q", label, view)
		}
	}

	assertNoBg("normal")
	d.testing = true
	assertNoBg("testing")
	d.testing = false
	d.saving = true
	assertNoBg("saving")
	d.saving = false
	d.errorText = "authentication failed"
	assertNoBg("error")
}

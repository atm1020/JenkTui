package errorpage

import (
	"errors"
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

type responseError struct {
	body      string
	truncated bool
}

func (e responseError) Error() string {
	return "Jenkins returned HTTP 500 Internal Server Error: HTML instead of JSON"
}
func (e responseError) HTMLResponseBody() (string, bool) { return e.body, e.truncated }

func TestCopyHTML(t *testing.T) {
	const body = "<!doctype html><html><body>diagnostic fixture</body></html>"
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Error
	m := NewModel(fmt.Errorf("trigger: %w", responseError{body: body}), "Trigger failed", 160, 45, conf)
	if m.Init() != nil {
		t.Fatal("initialization must not copy HTML")
	}
	view := m.View()
	if strings.Contains(view, "<!doctype") || !strings.Contains(view, "sensitive data") || !m.keys.CopyHTML.Enabled() {
		t.Fatal("dialog must offer copying with a warning, not render HTML")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd == nil || !reflect.DeepEqual(cmd(), tea.SetClipboard(body)()) {
		t.Fatal("copy must send the exact original HTML to the clipboard")
	}
	if !strings.Contains(m.View(), "HTML sent to clipboard") {
		t.Fatal("missing copy feedback")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil {
		t.Fatal("escape must close the dialog")
	}
	if _, ok := cmd().(util.CloseDialogMsg); !ok {
		t.Fatal("expected close message")
	}
	m.CleanUp()
	if m.body != "" || m.keys.CopyHTML.Enabled() {
		t.Fatal("cleanup must release the diagnostic payload")
	}
}

func TestCopyHTMLUnavailable(t *testing.T) {
	m := NewModel(errors.New("network unavailable"), "Failed", 160, 45, config.GetDefaultConfig().KeyMapConfig.Dialog.Error)
	if m.keys.CopyHTML.Enabled() || strings.Contains(m.View(), "copy HTML") {
		t.Fatal("ordinary errors must not offer HTML copying")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd != nil {
		t.Fatal("no clipboard command without HTML")
	}
}

func TestCopyHTMLCustomBindingAndTruncation(t *testing.T) {
	conf := context.ErrorDialogKeyMapConfig{CopyHTML: context.KeyBinding{"c"}, Close: context.KeyBinding{"q"}}
	m := NewModel(responseError{body: "<html>partial", truncated: true}, "Failed", 160, 45, conf)
	if !strings.Contains(m.View(), "truncated") || !strings.Contains(m.View(), "c copy HTML") {
		t.Fatal("missing truncation warning or configured binding")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd != nil {
		t.Fatal("default binding must not override custom config")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	if cmd == nil || !reflect.DeepEqual(cmd(), tea.SetClipboard("<html>partial")()) {
		t.Fatal("custom copy binding did not work")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatal("custom close binding did not work")
	}
}

func TestErrorDialogUsesFramedShellWithErrorAccentAndNoEmoji(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	theme := styles.GetTheme()
	errRGBA := color.RGBAModel.Convert(theme.Error).(color.RGBA)
	errFG := fmt.Sprintf("38;2;%d;%d;%d", errRGBA.R, errRGBA.G, errRGBA.B)

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Error
	m := NewModel(errors.New("connection refused by upstream Jenkins server"), "Jenkins connection failed", 160, 40, conf)

	view := m.View()
	if strings.Contains(view, "❌") {
		t.Fatalf("error dialog must not include legacy raw emoji prefix:\n%s", ansi.Strip(view))
	}
	if !strings.Contains(view, errFG) {
		t.Fatalf("error dialog frame must use theme.Error accent (%s)", errFG)
	}

	plainLines := strings.Split(ansi.Strip(view), "\n")
	top := plainLines[0]
	if !strings.HasPrefix(top, "╭") || !strings.Contains(top, "Jenkins connection failed") || !strings.Contains(top, "error") || !strings.HasSuffix(top, "╮") {
		t.Fatalf("top border missing framed error title/subtitle: %q", top)
	}
	footer := plainLines[len(plainLines)-2]
	if !strings.Contains(footer, "esc close") {
		t.Fatalf("footer row missing close hint: %q", footer)
	}
}

func TestErrorDialogWrapsLongDetailsAndClampsOnShortTerminals(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Error
	longErr := errors.New("failed to reach https://jenkins.internal.example.com/job/DevTeam/job/Frontend/job/mobile-app/145/wfapi/describe\n\n" +
		strings.Repeat("detailed diagnostic context ", 16))
	m := NewModel(longErr, "Error", 90, 14, conf)

	w, h := m.Dimensions()
	if w > 90 {
		t.Fatalf("width %d exceeds terminal width 90", w)
	}
	if maxH := dialogshell.MaxOverlayHeight(14); h > maxH {
		t.Fatalf("height %d exceeds max overlay height %d", h, maxH)
	}

	plainLines := strings.Split(ansi.Strip(m.View()), "\n")
	for i, line := range plainLines {
		if lw := ansi.StringWidth(line); lw != w {
			t.Errorf("line %d width = %d, want %d (%q)", i, lw, w, line)
		}
	}
	// Title "Error" should not duplicate an "error" subtitle.
	if strings.Count(strings.ToLower(plainLines[0]), "error") != 1 {
		t.Errorf("top border duplicated error label: %q", plainLines[0])
	}
	if !strings.Contains(plainLines[len(plainLines)-2], "esc close") {
		t.Errorf("short terminal lost footer close hint: %q", plainLines[len(plainLines)-2])
	}
}

type longResponseError struct {
	msg       string
	body      string
	truncated bool
}

func (e longResponseError) Error() string                    { return e.msg }
func (e longResponseError) HTMLResponseBody() (string, bool) { return e.body, e.truncated }

// Regression test for F001: a long diagnostic message with an HTML response on
// a short terminal must keep the sensitivity/truncation warning visible and
// allow scrolling to read the full error details.
func TestErrorDialogPreservesHTMLWarningAndScrollsLongDiagnostics(t *testing.T) {
	var details []string
	for i := range 12 {
		details = append(details, fmt.Sprintf("• missing-plugin-%02d (plugin-%02d)", i+1, i+1))
	}
	details = append(details, "final-diagnostic-line")

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Error
	err := longResponseError{
		msg:       strings.Join(details, "\n"),
		body:      "<html><body>secret</body></html>",
		truncated: true,
	}
	m := NewModel(err, "Missing Required Plugins", 160, 15, conf)

	initial := ansi.Strip(m.View())
	if !strings.Contains(initial, "HTML may contain sensitive data") || !strings.Contains(initial, "Response is truncated.") {
		t.Fatalf("HTML sensitivity/truncation warning was clipped on short terminal:\n%s", initial)
	}
	if !strings.Contains(initial, "y copy HTML") {
		t.Fatalf("copy HTML hint missing:\n%s", initial)
	}
	if !strings.Contains(initial, "↑/↓ scroll") {
		t.Fatalf("scroll hint missing for overflowing error details:\n%s", initial)
	}
	if strings.Contains(initial, "final-diagnostic-line") {
		t.Fatalf("expected error details to overflow initial window:\n%s", initial)
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	scrolled := ansi.Strip(m.View())
	if !strings.Contains(scrolled, "final-diagnostic-line") {
		t.Fatalf("scrolling did not reveal overflowing error details:\n%s", scrolled)
	}
	if !strings.Contains(scrolled, "HTML may contain sensitive data") || !strings.Contains(scrolled, "Response is truncated.") {
		t.Fatalf("HTML warning disappeared after scrolling:\n%s", scrolled)
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	copied := ansi.Strip(m.View())
	if !strings.Contains(copied, "HTML sent to clipboard.") {
		t.Fatalf("copy confirmation missing on short terminal:\n%s", copied)
	}
}

func TestErrorDialogCustomBindingWinsOverScrollKeys(t *testing.T) {
	var details []string
	for i := range 15 {
		details = append(details, fmt.Sprintf("line %d", i+1))
	}
	conf := context.ErrorDialogKeyMapConfig{
		Close:    context.KeyBinding{"j"},
		CopyHTML: context.KeyBinding{"y"},
	}
	m := NewModel(errors.New(strings.Join(details, "\n")), "Failed", 120, 12, conf)
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if cmd == nil {
		t.Fatal("configured Close binding 'j' was shadowed by scroll key")
	}
	if _, ok := cmd().(util.CloseDialogMsg); !ok {
		t.Fatal("expected CloseDialogMsg from configured 'j' binding")
	}
}

func TestErrorDialogKeepsTransparentCanvas(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.Error
	cases := []struct {
		name  string
		model *Model
	}{
		{
			name:  "plain error",
			model: NewModel(errors.New("connection refused"), "Jenkins connection failed", 160, 45, conf),
		},
		{
			name:  "html response warning",
			model: NewModel(responseError{body: "<html>401</html>", truncated: true}, "Jenkins connection failed", 160, 45, conf),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := tc.model.View()
			if strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
				t.Fatalf("%s painted a background SGR instead of using the shared transparent canvas:\n%q", tc.name, view)
			}
		})
	}

	htmlModel := NewModel(responseError{body: "<html>401</html>"}, "Jenkins connection failed", 160, 45, conf)
	_, _ = htmlModel.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if view := htmlModel.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("copied HTML state painted a background SGR instead of staying transparent:\n%q", view)
	}
}

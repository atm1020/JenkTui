package paramsview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func testKeymapConf() context.ParamsViewDialogKeyMapConfig {
	return context.ParamsViewDialogKeyMapConfig{
		Close: context.KeyBinding{"esc"},
	}
}

func TestNewParamsDialog(t *testing.T) {
	params := []gojenkins.BuildParameter{
		{Name: "BRANCH", Value: "main"},
	}

	d := NewParamsDialog(params, 100, testKeymapConf())

	if d == nil {
		t.Fatal("NewParamsDialog returned nil")
		return
	}
	if len(d.params) != 1 {
		t.Errorf("params length = %d, want 1", len(d.params))
	}
	if d.width != 100 {
		t.Errorf("width = %d, want 100", d.width)
	}
	if got := ansi.Strip(d.View()); !strings.Contains(got, "esc close") {
		t.Errorf("dialog footer missing close hint:\n%s", got)
	}
}

func TestNewParamsDialog_EmptyParams(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	if d == nil {
		t.Fatal("NewParamsDialog returned nil")
		return
	}
	if len(d.params) != 0 {
		t.Errorf("params length = %d, want 0", len(d.params))
	}
}

func TestInit_ReturnsNil(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	cmd := d.Init()
	if cmd != nil {
		t.Error("Init() should return nil")
	}
}

func TestUpdate_CloseKey_SendsCloseDialogMsg(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	msg := tea.KeyPressMsg{Code: tea.KeyEscape}
	_, cmd := d.Update(msg)

	if cmd == nil {
		t.Fatal("Update with close key should return a cmd")
	}

	result := cmd()
	if _, ok := result.(util.CloseDialogMsg); !ok {
		t.Errorf("cmd should produce CloseDialogMsg, got %T", result)
	}
}

func TestUpdate_OtherKey_ReturnsNilCmd(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	msg := tea.KeyPressMsg{Code: tea.KeyTab}
	returned, cmd := d.Update(msg)

	if cmd != nil {
		t.Error("Update with non-close key should return nil cmd")
	}
	if returned != d {
		t.Error("Update should return the same dialog")
	}
}

func TestUpdate_NonKeyMsg_ReturnsNilCmd(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	_, cmd := d.Update(tea.WindowSizeMsg{Width: 100, Height: 50})

	if cmd != nil {
		t.Error("Update with non-key msg should return nil cmd")
	}
}

func TestView_EmptyParams_ShowsFramedEmptyState(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())
	plain := ansi.Strip(d.View())

	for _, want := range []string{
		"╭─ Build Parameters",
		"No parameters used for this build",
		"esc close",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("empty params view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "0 params") {
		t.Fatalf("empty params view should omit count subtitle:\n%s", plain)
	}
}

func TestView_WithParams_AlignsColumnsAndRendersSeparators(t *testing.T) {
	params := []gojenkins.BuildParameter{
		{Name: "ENV", Value: "staging"},
		{Name: "DEPLOY_REGION", Value: "us-central1"},
		{Name: "OPTIONAL_FLAG", Value: ""},
	}

	d := NewParamsDialog(params, 100, testKeymapConf())
	plain := ansi.Strip(d.View())

	for _, want := range []string{
		"╭─ Build Parameters",
		"3 params",
		"ENV",
		"staging",
		"DEPLOY_REGION",
		"us-central1",
		"OPTIONAL_FLAG",
		"—",
		"esc close",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("params view missing %q:\n%s", want, plain)
		}
	}

	var envCol, regionCol, sepCount int
	for _, line := range strings.Split(plain, "\n") {
		if idx := strings.Index(line, "staging"); idx >= 0 {
			envCol = ansi.StringWidth(line[:idx])
		}
		if idx := strings.Index(line, "us-central1"); idx >= 0 {
			regionCol = ansi.StringWidth(line[:idx])
		}
		if strings.HasPrefix(line, "│  ──") {
			sepCount++
		}
	}
	if envCol == 0 || envCol != regionCol {
		t.Fatalf("parameter values not aligned: staging col=%d, us-central1 col=%d\n%s", envCol, regionCol, plain)
	}
	if sepCount != 2 {
		t.Fatalf("expected 2 subtle row separators between 3 params, got %d:\n%s", sepCount, plain)
	}
}

func TestView_LongValuesWrapCleanlyAndKeepUniformFrameWidth(t *testing.T) {
	params := []gojenkins.BuildParameter{
		{
			Name:  "RELEASE_NOTES",
			Value: "This is a long parameter value that should wrap across multiple aligned lines without overflowing the modal frame.",
		},
		{
			Name:  "ARTIFACT_URL",
			Value: "https://artifacts.internal.example.com/builds/2026/12/22/very-long-unbreakable-token-0123456789abcdef",
		},
		{
			Name:  "MULTILINE",
			Value: "line one\n\x1b[31mline two\x1b[0m",
		},
	}

	for _, width := range []int{20, 26, 48, 84} {
		d := NewParamsDialog(params, width, testKeymapConf())
		d.SetWindowHeight(30)
		plain := ansi.Strip(d.View())
		lines := strings.Split(plain, "\n")
		outerW := ansi.StringWidth(lines[0])
		if outerW > width {
			t.Fatalf("width=%d: outerW=%d exceeds terminal width:\n%s", width, outerW, plain)
		}
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != outerW {
				t.Fatalf("width=%d: line %d width=%d, want %d:\n%s", width, i, got, outerW, plain)
			}
		}
	}
}

func TestView_ScrollsWhenParamsExceedViewportHeight(t *testing.T) {
	params := make([]gojenkins.BuildParameter, 12)
	for i := range params {
		params[i] = gojenkins.BuildParameter{
			Name:  fmt.Sprintf("PARAM_%02d", i+1),
			Value: fmt.Sprintf("value-%02d", i+1),
		}
	}

	d := NewParamsDialog(params, 80, testKeymapConf())
	d.SetWindowHeight(14)

	initial := ansi.Strip(d.View())
	if !strings.Contains(initial, "12 params") {
		t.Fatalf("expected count subtitle:\n%s", initial)
	}
	if !strings.Contains(initial, "↑/↓ scroll") {
		t.Fatalf("overflowing params dialog missing scroll hint:\n%s", initial)
	}
	if !strings.Contains(initial, "PARAM_01") || strings.Contains(initial, "PARAM_12") {
		t.Fatalf("expected top of params list before scrolling:\n%s", initial)
	}

	// Jump to bottom with G and verify last parameter becomes visible.
	_, _ = d.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	bottom := ansi.Strip(d.View())
	if !strings.Contains(bottom, "PARAM_12") || strings.Contains(bottom, "PARAM_01") {
		t.Fatalf("expected bottom of params list after G:\n%s", bottom)
	}

	// Custom close binding matching a scroll key must still close.
	custom := NewParamsDialog(params, 80, context.ParamsViewDialogKeyMapConfig{
		Close: context.KeyBinding{"j"},
	})
	custom.SetWindowHeight(14)
	_, cmd := custom.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if cmd == nil {
		t.Fatal("custom close key 'j' should close instead of scrolling")
	}
	if _, ok := cmd().(util.CloseDialogMsg); !ok {
		t.Fatalf("expected CloseDialogMsg, got %T", cmd())
	}
}

func TestParamsDialogKeepsTransparentCanvas(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	for name, params := range map[string][]gojenkins.BuildParameter{
		"populated": {
			{Name: "BRANCH", Value: "main"},
			{Name: "ENV", Value: "staging"},
		},
		"empty": nil,
	} {
		t.Run(name, func(t *testing.T) {
			d := NewParamsDialog(params, 100, testKeymapConf())
			d.SetWindowHeight(24)
			if view := d.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
				t.Fatalf("params dialog painted background SGR instead of staying transparent:\n%q", view)
			}
		})
	}
}

func TestUpdateFooter_ReturnsNil(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())

	cmd := d.UpdateFooter()
	if cmd != nil {
		t.Error("UpdateFooter() should return nil")
	}
}

func TestKeyMap_ReturnsBindings(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())
	km := d.KeyMap()

	bindings := km.ShortHelp()
	if len(bindings) != 1 {
		t.Errorf("ShortHelp bindings = %d, want 1", len(bindings))
	}
	if !key.Matches(tea.KeyPressMsg{Code: tea.KeyEscape}, bindings[0]) {
		t.Error("close binding should match escape key")
	}
}

func TestKeyMap_FullHelp(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())
	km := d.KeyMap()

	groups := km.FullHelp()
	if len(groups) != 1 {
		t.Errorf("FullHelp groups = %d, want 1", len(groups))
	}
	if len(groups[0]) != 1 {
		t.Errorf("FullHelp group[0] bindings = %d, want 1", len(groups[0]))
	}
}

func TestDimensions_ReturnsPositiveValuesAndRespectsWindowHeight(t *testing.T) {
	d := NewParamsDialog(nil, 80, testKeymapConf())
	d.SetWindowHeight(24)
	w, h := d.Dimensions()

	if w <= 0 || w > 80 {
		t.Errorf("width = %d, want in (0, 80]", w)
	}
	if h <= 0 || h > dialogshell.MaxOverlayHeight(24) {
		t.Errorf("height = %d, want in (0, %d]", h, dialogshell.MaxOverlayHeight(24))
	}
}

func TestDimensions_WithParams(t *testing.T) {
	params := []gojenkins.BuildParameter{
		{Name: "BRANCH", Value: "main"},
		{Name: "ENV", Value: "staging"},
	}

	d := NewParamsDialog(params, 120, testKeymapConf())
	w, h := d.Dimensions()

	if w <= 0 {
		t.Errorf("width = %d, want > 0", w)
	}
	if h <= 0 {
		t.Errorf("height = %d, want > 0", h)
	}
}

func TestUpdate_MultipleCloseKeys(t *testing.T) {
	conf := context.ParamsViewDialogKeyMapConfig{
		Close: context.KeyBinding{"esc", "q"},
	}
	d := NewParamsDialog(nil, 80, conf)

	// Test esc
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil {
		t.Error("esc should trigger close")
	}

	// Test q
	_, cmd = d.Update(tea.KeyPressMsg{Code: 'q'})
	if cmd == nil {
		t.Error("q should trigger close")
	}
}

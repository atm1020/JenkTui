package styles

import (
	"image/color"
	"strings"
	"testing"
)

const githubBgANSI = "48;2;13;17;23m"

// The app surface comes from OSC 11 (tea.View.BackgroundColor), so
// base-derived styles must NOT paint BgBase themselves — in terminals without
// OSC 11 support that renders as mismatched background patches.
func TestSurfaceStylesDoNotPaintThemeBackground(t *testing.T) {
	SwitchTheme(Github)
	s := GetTheme().S()

	tests := []struct {
		name   string
		render string
	}{
		{name: "base", render: s.Base.Render("base")},
		{name: "text", render: s.Text.Render("text")},
		{name: "title", render: s.Title.Render("title")},
		{name: "subtitle", render: s.Subtitle.Render("subtitle")},
		{name: "list title", render: s.ListDelegate.NormalTitle.Render("job")},
		{name: "list description", render: s.ListDelegate.NormalDesc.Render("desc")},
		{name: "folder icon", render: s.StyledIcons.Folder},
		{name: "attachment icon", render: s.StyledIcons.Attachment},
		{name: "dialog border", render: s.DialogBorder.Render("dialog")},
		{name: "stage box success", render: s.StageBox.Success.Render("Prepare")},
		{name: "stage box pending", render: s.StageBox.Pending.Render("Deploy")},
		{name: "gutter line number", render: s.Gutter.LineNumber.Render("  1")},
		{name: "gutter separator", render: s.Gutter.Separator.Render("│")},
		{name: "spinner", render: s.Spinner.Render("x")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// No background SGR of any kind: the old stage fills were
			// alpha-tinted BgBase variants, so checking only for the exact
			// BgBase sequence would miss them.
			if strings.Contains(tt.render, "[48;") || strings.Contains(tt.render, githubBgANSI) {
				t.Fatalf("surface style paints a background; rely on OSC 11 instead: %q", tt.render)
			}
		})
	}
}

func TestSetFocusDimmedSwapsOnlyTheFocusAccent(t *testing.T) {
	t.Cleanup(func() { SetFocusDimmed(false) })
	base := GetTheme()

	SetFocusDimmed(true)
	dim := GetTheme()
	if dim == base {
		t.Fatal("dimmed theme must be a distinct pointer so section caches re-render")
	}
	if dim.StageFocusedBorder != base.Border {
		t.Errorf("dimmed StageFocusedBorder = %v, want the plain border %v", dim.StageFocusedBorder, base.Border)
	}
	if !dim.FocusDimmed {
		t.Error("dimmed theme should mark FocusDimmed = true")
	}
	if dim.Highlight != base.Highlight {
		t.Error("dimming should not mutate general-purpose Highlight color")
	}
	if got := dim.S().SelectedBorder.Render("x"); got != dim.S().DefaultBorder.Render("x") {
		t.Errorf("dimmed SelectedBorder should match DefaultBorder; got %q, want %q", got, dim.S().DefaultBorder.Render("x"))
	}
	if dim.Primary != base.Primary || dim.Running != base.Running || dim.Warning != base.Warning {
		t.Error("dimming changed colors other than the focus accent")
	}
	if GetTheme() != dim {
		t.Error("dimmed theme should be reused while the theme is unchanged")
	}

	SetFocusDimmed(false)
	if GetTheme() != base {
		t.Error("undimming must restore the original theme")
	}
}

func TestDialogBorderFollowsGeneralDialogBackground(t *testing.T) {
	SwitchTheme(Github)
	t.Cleanup(func() { SwitchTheme(Github) })

	if got := GetTheme().S().DialogBorder.Render("dialog"); strings.Contains(got, "[48;") || strings.Contains(got, ";48;") {
		t.Fatalf("default DialogBorder should stay transparent, got %q", got)
	}

	custom := *GetTheme()
	custom.DialogBackground = color.RGBA{R: 25, G: 29, B: 36, A: 255}
	custom.styles = nil
	if got := custom.S().DialogBorder.Render("dialog"); !strings.Contains(got, "48;2;25;29;36") {
		t.Fatalf("configured DialogBackground should paint DialogBorder, got %q", got)
	}
}

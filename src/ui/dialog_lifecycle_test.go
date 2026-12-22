package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/artifactselector"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/buildparams"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/confirm"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/errorpage"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/globalsearch"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/nodeselector"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/paramsview"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/themeselector"
	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/atm1020/jenktui/src/ui/router"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

// countingDialog records how often the shell releases it.
type countingDialog struct {
	cleanups int
}

func (d *countingDialog) Init() tea.Cmd { return nil }
func (d *countingDialog) Update(tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	return d, nil
}
func (d *countingDialog) View() string           { return "" }
func (d *countingDialog) UpdateFooter() tea.Cmd  { return nil }
func (d *countingDialog) CleanUp() tea.Cmd       { d.cleanups++; return nil }
func (d *countingDialog) Dimensions() (int, int) { return 0, 0 }
func (d *countingDialog) KeyMap() help.KeyMap    { return nil }

type tallDialog struct{ countingDialog }

func (d *tallDialog) View() string {
	return strings.Repeat("dialog line\n", 40)
}
func (d *tallDialog) Dimensions() (int, int) { return 20, 40 }

func TestShellCleansUpDialogOnEveryReplacement(t *testing.T) {
	cases := map[string]func(*App){
		"swap":     func(a *App) { a.handleOpenDialog(util.OpenDialogMsg{Dialog: &countingDialog{}}) },
		"close":    func(a *App) { a.handleCloseDialog(util.CloseDialogMsg{}) },
		"navigate": func(a *App) { a.handleNavigate(router.NavigateMsg{Model: testViewModel{}}) },
		"error":    func(a *App) { a.handleError(util.ErrorMsg{Error: errors.New("boom"), Title: "Error"}) },
	}
	for name, replace := range cases {
		t.Run(name, func(t *testing.T) {
			app := buildNavigationApp(t)
			old := &countingDialog{}
			app.handleOpenDialog(util.OpenDialogMsg{Dialog: old})

			replace(app)

			if old.cleanups != 1 {
				t.Fatalf("CleanUp calls = %d, want 1", old.cleanups)
			}
		})
	}
}

func TestDialogDoesNotCoverTheFooter(t *testing.T) {
	app := buildNavigationApp(t)
	app.maxHeight = 12
	app.header = header.NewModel()
	app.footer = footer.NewModel(app.ctx, "ada")
	_, _ = app.footer.Update(tea.WindowSizeMsg{Width: app.wWidth, Height: app.maxHeight})
	_, _ = app.footer.Update(util.FooterUrlMsg{Url: "DevTeam / mobile-app"})
	app.dialog = &tallDialog{}

	view := app.View().Content
	lines := strings.Split(view, "\n")
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "ada") || !strings.Contains(lines[len(lines)-1], "mobile-app") {
		t.Fatalf("footer is not the bottom line:\n%s", view)
	}
}

func TestStaleCloseDoesNotDismissReplacementDialog(t *testing.T) {
	app := buildNavigationApp(t)
	old := &countingDialog{}
	next := &countingDialog{}
	app.handleOpenDialog(util.OpenDialogMsg{Dialog: old})
	app.handleOpenDialog(util.OpenDialogMsg{Dialog: next})

	if cmd := app.handleCloseDialog(util.CloseDialogMsg{Dialog: old}); cmd != nil {
		t.Fatal("stale close returned a command")
	}
	if app.dialog != next {
		t.Fatal("stale close dismissed the dialog that replaced it")
	}
	if next.cleanups != 0 {
		t.Fatalf("replacement CleanUp calls = %d, want 0", next.cleanups)
	}
}

type themeObservingPage struct {
	testViewModel
	seen *styles.Theme
}

func (p *themeObservingPage) View() string {
	p.seen = styles.GetTheme()
	return "page"
}

type themeObservingDialog struct {
	countingDialog
	seen *styles.Theme
}

func (d *themeObservingDialog) View() string {
	d.seen = styles.GetTheme()
	return "dialog"
}

// TestShellDimsPageFocusWhileDialogIsOpen: only the dialog should look
// focused, so the page behind it loses its accent border during View until the
// dialog closes, while background code outside View still sees the normal theme.
func TestShellDimsPageFocusWhileDialogIsOpen(t *testing.T) {
	app := buildNavigationApp(t)
	app.header = header.NewModel()
	app.footer = footer.NewModel(app.ctx, "ada")
	styles.SetFocusDimmed(false)
	t.Cleanup(func() { styles.SetFocusDimmed(false) })
	plain := styles.GetTheme()

	page := &themeObservingPage{}
	app.router.Update(router.NavigateMsg{Model: page})

	dlg := &themeObservingDialog{}
	app.handleOpenDialog(util.OpenDialogMsg{Dialog: dlg})
	if styles.GetTheme() != plain {
		t.Fatal("opening a dialog must not leave global theme dimmed outside View")
	}

	_ = app.View()
	if page.seen == nil || page.seen == plain || !page.seen.FocusDimmed || page.seen.StageFocusedBorder != page.seen.Border {
		t.Fatal("rendering a covered page should dim its focus accent")
	}
	if dlg.seen != plain {
		t.Fatal("rendering the open dialog should keep the un-dimmed theme")
	}
	if styles.GetTheme() != plain {
		t.Fatal("View must restore the un-dimmed theme before returning")
	}

	app.handleCloseDialog(util.CloseDialogMsg{})
	_ = app.View()
	if page.seen != plain {
		t.Fatal("closing the dialog should restore the page's focus accent")
	}
}

type framedTestPage struct {
	testViewModel
	width  int
	height int
}

func (p *framedTestPage) View() string {
	return block.RenderFrame(block.FrameOpts{
		Title:  "jobs",
		Width:  p.width,
		Height: p.height,
		Active: true,
	}, "background row")
}

func TestFramedConfirmAndErrorDialogsCenterOverDimmedPage(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	styles.SetFocusDimmed(false)
	t.Cleanup(func() { styles.SetFocusDimmed(false) })

	cases := []struct {
		name      string
		wantTitle string
		build     func(*App) util.JenkTuiDialogModel
	}{
		{
			name:      "confirm",
			wantTitle: "╭─ Confirm",
			build: func(a *App) util.JenkTuiDialogModel {
				dlg := confirm.NewConfirmDialog("Trigger build?", nil, nil, a.ctx.Config.KeyMapConfig.Dialog.Confirm)
				dlg.SetWindowWidth(a.wWidth)
				return dlg
			},
		},
		{
			name:      "error",
			wantTitle: "╭─ Trigger failed",
			build: func(a *App) util.JenkTuiDialogModel {
				return errorpage.NewModel(errors.New("HTTP 500"), "Trigger failed", a.wWidth, a.wHeight, a.ctx.Config.KeyMapConfig.Dialog.Error)
			},
		},
		{
			name:      "global_search",
			wantTitle: "╭─ Global Search",
			build: func(a *App) util.JenkTuiDialogModel {
				return globalsearch.NewGlobalSearchDialogCmp(a.ctx, a.wWidth, a.wHeight)
			},
		},
		{
			name:      "favorites",
			wantTitle: "╭─ Favorites",
			build: func(a *App) util.JenkTuiDialogModel {
				return globalsearch.NewFavoritesDialog(a.ctx, a.wWidth, a.wHeight)
			},
		},
		{
			name:      "theme_selector",
			wantTitle: "╭─ Select Theme",
			build: func(a *App) util.JenkTuiDialogModel {
				return themeselector.NewThemeSelectorDialog(a.ctx, a.wWidth, a.wHeight, styles.Github)
			},
		},
		{
			name:      "node_selector",
			wantTitle: "╭─ Select node to copy",
			build: func(a *App) util.JenkTuiDialogModel {
				return nodeselector.New(a.ctx, []nodeselector.NodeItem{
					nodeselector.NewNodeItem("linux-agent-01", []string{"Build"}),
					nodeselector.NewNodeItem("", []string{"Deploy"}),
				}, a.wWidth, a.wHeight)
			},
		},
		{
			name:      "artifact_selector",
			wantTitle: "╭─ Download artifacts",
			build: func(a *App) util.JenkTuiDialogModel {
				return artifactselector.New(
					[]gojenkins.Artifact{
						{FileName: "app.jar"},
						{FileName: "coverage.csv"},
					},
					a.wWidth,
					a.wHeight,
					nil,
					a.ctx.Config.KeyMapConfig.Dialog.ArtifactSelector,
				)
			},
		},
		{
			name:      "params_view",
			wantTitle: "╭─ Build Parameters",
			build: func(a *App) util.JenkTuiDialogModel {
				dlg := paramsview.NewParamsDialog(
					[]gojenkins.BuildParameter{
						{Name: "BRANCH", Value: "main"},
						{Name: "ENV", Value: "staging"},
					},
					a.wWidth,
					a.ctx.Config.KeyMapConfig.Dialog.ParamsView,
				)
				dlg.SetWindowHeight(a.wHeight)
				return dlg
			},
		},
		{
			name:      "build_params",
			wantTitle: "╭─ Build deploy-service",
			build: func(a *App) util.JenkTuiDialogModel {
				return buildparams.NewBuildParamsDialog(
					a.ctx,
					nil,
					"deploy-service",
					[]gojenkins.ParameterDefinition{
						{Name: "ENVIRONMENT", Type: "ChoiceParameterDefinition", Choices: []string{"staging", "prod"}},
						{Name: "DRY_RUN", Type: "BooleanParameterDefinition"},
					},
					a.wWidth,
					func(map[string]string) tea.Cmd { return nil },
					nil,
					a.ctx.Config.KeyMapConfig.Dialog.BuildParams,
				)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := buildNavigationApp(t)
			app.wWidth = 100
			app.wHeight = 20
			app.maxHeight = 22
			app.header = header.NewModel()
			app.footer = footer.NewModel(app.ctx, "ada")
			_, _ = app.footer.Update(tea.WindowSizeMsg{Width: app.wWidth, Height: app.maxHeight})
			app.router.Update(router.NavigateMsg{Model: &framedTestPage{width: 100, height: 20}})

			dlg := tc.build(app)
			app.handleOpenDialog(util.OpenDialogMsg{Dialog: dlg})

			rendered := app.View().Content
			lines := strings.Split(ansi.Strip(rendered), "\n")
			if len(lines) < 4 {
				t.Fatalf("rendered app too short:\n%s", ansi.Strip(rendered))
			}

			dlgW, _ := dlg.Dimensions()
			wantCol := max(0, (app.wWidth-dlgW)/2)
			topOverlayLine := lines[2]
			idx := strings.Index(topOverlayLine, tc.wantTitle)
			if idx < 0 {
				t.Fatalf("overlay line missing %q:\n%q", tc.wantTitle, topOverlayLine)
			}
			gotCol := ansi.StringWidth(topOverlayLine[:idx])
			if gotCol != wantCol {
				t.Errorf("dialog top border column = %d, want %d\nline=%q", gotCol, wantCol, topOverlayLine)
			}
			// Footer should remain at the bottom line.
			if !strings.Contains(lines[len(lines)-1], "ada") {
				t.Errorf("footer missing at bottom line: %q", lines[len(lines)-1])
			}
		})
	}
}

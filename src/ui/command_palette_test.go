package ui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/commandpalette"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/globalsearch"
	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/atm1020/jenktui/src/ui/components/job"
	"github.com/charmbracelet/x/ansi"
)

func TestCommandPaletteOpensSearchWithoutChangingItsShortcut(t *testing.T) {
	a := buildNavigationApp(t)
	_, _ = a.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if a.dialog != nil {
		t.Fatalf("lowercase p opened %T", a.dialog)
	}
	_, _ = a.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	d, ok := a.dialog.(*commandpalette.Dialog)
	if !ok {
		t.Fatalf("P opened %T", a.dialog)
	}
	_, _ = a.Update(tea.PasteMsg{Content: "jobs"})
	_, cmd := a.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("no selection")
	}
	_, _ = a.Update(cmd())
	search, ok := a.dialog.(*globalsearch.GlobalSearchDialogCmp)
	if !ok {
		t.Fatalf("palette selection opened %T", a.dialog)
	}
	_, _ = a.Update(commandpalette.SelectedMsg{Dialog: d, Action: commandpalette.Help})
	if a.dialog != search || a.helpLevel != HelpHidden {
		t.Fatal("stale palette selection changed the UI")
	}
	a.replaceDialog(nil)
	_, _ = a.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if _, ok := a.dialog.(*globalsearch.GlobalSearchDialogCmp); !ok {
		t.Fatalf("Ctrl+P opened %T", a.dialog)
	}
}

func TestCommandPaletteCopyNodeContextualOnBuildAndJobPages(t *testing.T) {
	// On Home, Copy Node is not listed.
	homeApp := buildNavigationApp(t)
	_, _ = homeApp.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if homeApp.dialog == nil {
		t.Fatal("P did not open command palette on Home")
	}
	if strings.Contains(ansi.Strip(homeApp.dialog.View()), "Copy Node") {
		t.Fatalf("Home command palette should not list Copy Node:\n%s", ansi.Strip(homeApp.dialog.View()))
	}

	// On Build page, Copy Node is listed with shortcut and copies the build's node.
	buildApp := buildNavigationApp(t)
	buildModel := build.NewModel(buildApp.ctx, gojenkins.PipelineRun{
		ID: "20", Name: "#20", Status: "SUCCESS",
		Stages: []gojenkins.PipelineNode{{ID: "6", Name: "Build", Status: "SUCCESS", ExecNode: "k8s-pod-abc12"}},
	}, 120, 40)
	buildApp.router.SetInitialView(buildModel)

	_, _ = buildApp.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if buildApp.dialog == nil || !strings.Contains(ansi.Strip(buildApp.dialog.View()), "Copy Node") {
		t.Fatalf("Build command palette missing Copy Node:\n%v", buildApp.dialog)
	}
	_, _ = buildApp.Update(tea.PasteMsg{Content: "copy node"})
	_, cmd := buildApp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter on Copy Node returned nil command")
	}
	_, actionCmd := buildApp.Update(cmd())
	if actionCmd == nil {
		t.Fatal("palette selection for Copy Node returned nil command")
	}
	if !commandContainsClipboard(actionCmd, "k8s-pod-abc12") {
		t.Fatalf("Build palette Copy Node did not emit clipboard copy for k8s-pod-abc12")
	}

	// On Job page, Copy Node is listed and copies the selected build's node.
	jobApp := buildNavigationApp(t)
	jenkinsJob := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo", URL: "http://jenkins/job/demo/"}}
	jobModel := job.NewModel(jobApp.ctx, 120, 40, jenkinsJob)
	_, _ = jobModel.Update(job.JobLoadedMsg{
		Job: jenkinsJob,
		PipelineRuns: []gojenkins.PipelineRun{{
			ID: "7", Name: "#7", Status: "SUCCESS",
			Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "SUCCESS", ExecNode: "linux-agent-9"}},
		}},
	})
	jobApp.router.SetInitialView(jobModel)

	_, _ = jobApp.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if jobApp.dialog == nil || !strings.Contains(ansi.Strip(jobApp.dialog.View()), "Copy Node") {
		t.Fatalf("Job command palette missing Copy Node:\n%v", jobApp.dialog)
	}
	_, _ = jobApp.Update(tea.PasteMsg{Content: "pod"})
	_, cmd = jobApp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter on Copy Node (alias pod) returned nil command")
	}
	_, actionCmd = jobApp.Update(cmd())
	if !commandContainsClipboard(actionCmd, "linux-agent-9") {
		t.Fatalf("Job palette Copy Node did not emit clipboard copy for linux-agent-9")
	}
}

func TestCommandPaletteAndNotificationStyleRenderInFramedOverlay(t *testing.T) {
	a := buildNavigationApp(t)
	a.header = header.NewModel()
	a.footer = footer.NewModel(a.ctx, "user")
	_, _ = a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	_, _ = a.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})

	plain := ansi.Strip(a.View().Content)
	if !strings.Contains(plain, "╭─ Command Palette ") {
		t.Fatalf("expected framed Command Palette in App.View():\n%s", plain)
	}
	if lines := strings.Split(plain, "\n"); len(lines) > 24 {
		t.Fatalf("App.View() exceeded window height: %d > 24", len(lines))
	}

	// Below the 80x24 minimum terminal size, the guard screen replaces the
	// overlay and preserves the open palette until the terminal grows back.
	_, _ = a.Update(tea.WindowSizeMsg{Width: 40, Height: 11})
	shortPlain := ansi.Strip(a.View().Content)
	if !strings.Contains(shortPlain, "Terminal too small:") || !strings.Contains(shortPlain, "40x11") {
		t.Fatalf("expected min-size guard on 40x11 terminal:\n%s", shortPlain)
	}
	if strings.Contains(shortPlain, "Command Palette") {
		t.Fatalf("expected Command Palette to be hidden by min-size guard:\n%s", shortPlain)
	}
	if lines := strings.Split(shortPlain, "\n"); len(lines) > 11 {
		t.Fatalf("short App.View() exceeded window height: %d > 11", len(lines))
	}

	// Open Notification Style from palette and verify framed overlay after resize recovery.
	_, _ = a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	recoveredPlain := ansi.Strip(a.View().Content)
	if !strings.Contains(recoveredPlain, "╭─ Command Palette ") {
		t.Fatalf("expected Command Palette to recover after resize to 80x24:\n%s", recoveredPlain)
	}
	_, _ = a.Update(tea.PasteMsg{Content: "notification"})
	_, cmd := a.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected command to open Notification Style")
	}
	_, _ = a.Update(cmd())

	notiPlain := ansi.Strip(a.View().Content)
	if !strings.Contains(notiPlain, "╭─ Notification Style ") || !strings.Contains(notiPlain, "current") {
		t.Fatalf("expected framed Notification Style chooser in App.View():\n%s", notiPlain)
	}
}

func commandContainsClipboard(cmd tea.Cmd, want string) bool {
	if cmd == nil {
		return false
	}
	wantMsg := tea.SetClipboard(want)()
	msg := cmd()
	if reflect.DeepEqual(msg, wantMsg) {
		return true
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, child := range batch {
			if commandContainsClipboard(child, want) {
				return true
			}
		}
	}
	return false
}

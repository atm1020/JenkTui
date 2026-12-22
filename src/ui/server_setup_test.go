package ui

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/serverselector"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/serversetup"
	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/charmbracelet/x/ansi"
)

func TestFirstRunStartsSetupWithoutClientOrStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)
	t.Setenv("LOCALAPPDATA", home)
	data, err := config.GetDataDir()
	if err != nil {
		t.Fatal(err)
	}
	subdirs, err := config.InitializeSubdirectories(data)
	if err != nil {
		t.Fatal(err)
	}
	app, err := InitAppModel(subdirs)
	if err != nil {
		t.Fatal(err)
	}
	if app.ctx.Jenkins != nil || app.ctx.RunStore != nil || app.ctx.PollManager != nil {
		t.Fatal("unconfigured app created connection resources")
	}
	_ = app.Init()
	d, ok := app.dialog.(*serversetup.Dialog)
	if !ok {
		t.Fatal("first run did not open setup")
	}
	_, _ = app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_ = app.View()
	cmd := app.cancelServerSetup(serversetup.CancelMsg{Dialog: d})
	if cmd == nil {
		t.Fatal("first-run cancel did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("first-run cancel did not exit cleanly")
	}
	dir, err := config.GetConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "server.json" {
			t.Fatal("cancel saved partial connection")
		}
	}
}

func TestSetupCancelReturnsToSelectorAndIgnoresStaleMessages(t *testing.T) {
	app := &App{ctx: &context.ProgramContext{Config: config.GetDefaultConfig(), ConfigDir: t.TempDir(), Servers: []context.ServerConfig{{ID: "id", Name: "Local", APIToken: "never-in-form"}}}, wWidth: 100}
	_ = app.openServerSetup("id")
	d, ok := app.dialog.(*serversetup.Dialog)
	if !ok {
		t.Fatal("edit did not open setup")
	}
	_ = app.cancelServerSetup(serversetup.CancelMsg{Dialog: d})
	if _, ok := app.dialog.(*serverselector.Dialog); !ok {
		t.Fatal("cancel did not return to selector")
	}
	if app.reloadSetupServer(serversetup.SavedMsg{Dialog: d}) != nil {
		t.Fatal("stale save accepted")
	}
	if app.connectSetupServer(setupServersLoadedMsg{dialog: d}) != nil {
		t.Fatal("stale server reload accepted")
	}
}

func TestServerSelectorAndSetupRenderInFramedOverlay(t *testing.T) {
	a := buildNavigationApp(t)
	a.ctx.Servers = []context.ServerConfig{
		{ID: "local", Name: "Local", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-a"},
		{ID: "staging", Name: "Staging", JenkinsURL: "https://staging.example.com", Username: "admin", APIToken: "secret-b"},
	}
	a.ctx.ServerConfig = &a.ctx.Servers[1]
	a.needsServerSelection = false
	a.header = header.NewModel()
	a.footer = footer.NewModel(a.ctx, "admin")
	_, _ = a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// Open Server Selector via ctrl+s and verify framed overlay + current badge.
	_, _ = a.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	selectorPlain := ansi.Strip(a.View().Content)
	if !strings.Contains(selectorPlain, "╭─ Select Jenkins server ") || !strings.Contains(selectorPlain, "current") {
		t.Fatalf("expected framed Server Selector with current badge:\n%s", selectorPlain)
	}
	if strings.Contains(selectorPlain, "secret-a") || strings.Contains(selectorPlain, "secret-b") {
		t.Fatalf("server selector overlay leaked credentials:\n%s", selectorPlain)
	}
	if lines := strings.Split(selectorPlain, "\n"); len(lines) > 24 {
		t.Fatalf("App.View() exceeded window height: %d > 24", len(lines))
	}

	// Open Edit Server Setup via 'e' and verify framed overlay.
	_, cmd := a.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if cmd == nil {
		t.Fatal("expected edit command from server selector")
	}
	_, _ = a.Update(cmd())
	setupPlain := ansi.Strip(a.View().Content)
	if !strings.Contains(setupPlain, "╭─ Edit Jenkins server ") || !strings.Contains(setupPlain, "Leave token unchanged") {
		t.Fatalf("expected framed Edit Jenkins server dialog:\n%s", setupPlain)
	}
	if strings.Contains(setupPlain, "secret-a") || strings.Contains(setupPlain, "secret-b") {
		t.Fatalf("server setup overlay leaked credentials:\n%s", setupPlain)
	}

	// Cancel returns to Server Selector cleanly.
	_, cancelCmd := a.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cancelCmd == nil {
		t.Fatal("expected cancel command from server setup")
	}
	_, _ = a.Update(cancelCmd())
	if _, ok := a.dialog.(*serverselector.Dialog); !ok {
		t.Fatalf("expected return to server selector, got %T", a.dialog)
	}
}

package ui

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/confirm"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/serverselector"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/serversetup"
	"github.com/atm1020/jenktui/src/ui/components/footer"
	"github.com/atm1020/jenktui/src/ui/components/header"
	"github.com/atm1020/jenktui/src/ui/util"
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

func runAllCmds(t *testing.T, a *App, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	var seen []tea.Msg
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		switch m := msg.(type) {
		case nil:
		case tea.BatchMsg:
			for _, sub := range m {
				walk(sub)
			}
		case serverselector.DeleteMsg,
			cancelDeleteServerMsg,
			serverDeletedMsg,
			util.CloseDialogMsg:
			seen = append(seen, m)
			_, next := a.Update(m)
			walk(next)
		default:
			// Record notifications and ignore cursor-blink, footer-tick, and unrelated background commands.
			seen = append(seen, m)
		}
	}
	walk(cmd)
	return seen
}

func newDeleteTestApp(t *testing.T, servers []context.ServerConfig, activeID string) *App {
	t.Helper()
	a := buildNavigationApp(t)
	a.ctx.ConfigDir = t.TempDir()
	a.ctx.DataDir = t.TempDir()
	if err := config.SaveServerConfigs(a.ctx.ConfigDir, servers); err != nil {
		t.Fatal(err)
	}
	a.ctx.Config.LastServerID = activeID
	if err := config.SaveConfig(a.ctx.ConfigDir, a.ctx.Config); err != nil {
		t.Fatal(err)
	}
	a.ctx.Servers = servers
	a.ctx.ServerConfig = findServerByID(a.ctx.Servers, activeID)
	a.needsServerSelection = false
	a.header = header.NewModel()
	username := ""
	if a.ctx.ServerConfig != nil {
		username = a.ctx.ServerConfig.Username
	}
	a.footer = footer.NewModel(a.ctx, username)
	_, _ = a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return a
}

func TestDeleteServerFlows(t *testing.T) {
	t.Run("cancel leaves config and selection unchanged", func(t *testing.T) {
		servers := []context.ServerConfig{
			{ID: "local", Name: "Local", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-local"},
			{ID: "staging", Name: "Staging", JenkinsURL: "https://staging.example.com", Username: "ops", APIToken: "secret-staging"},
		}
		a := newDeleteTestApp(t, servers, "local")
		_, _ = a.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		_, _ = a.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		_, cmd := a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
		runAllCmds(t, a, cmd)

		if _, ok := a.dialog.(*confirm.ConfirmDialog); !ok {
			t.Fatalf("expected confirm dialog after pressing d, got %T", a.dialog)
		}
		prompt := ansi.Strip(a.dialog.View())
		if !strings.Contains(prompt, "Staging") || strings.Contains(prompt, "secret-staging") || strings.Contains(prompt, "ops") {
			t.Fatalf("confirm prompt should name server without credentials:\n%s", prompt)
		}

		// Escape cancels and returns to server selector with cursor on Staging,
		// even when the confirm dialog's CloseDialogMsg arrives after cancel.
		_, cancelCmd := a.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		batch, ok := cancelCmd().(tea.BatchMsg)
		if !ok || len(batch) < 2 {
			t.Fatalf("expected batched close + cancel commands, got %T", cancelCmd())
		}
		for _, b := range slices.Backward(batch) {
			runAllCmds(t, a, b)
		}
		sel, ok := a.dialog.(*serverselector.Dialog)
		if !ok {
			t.Fatalf("expected server selector after cancel, got %T", a.dialog)
		}
		if !strings.Contains(findLine(ansi.Strip(sel.View()), "Staging"), "▸") {
			t.Fatalf("expected cursor preserved on Staging after cancel:\n%s", ansi.Strip(sel.View()))
		}
		loaded, err := config.LoadServerConfigs(a.ctx.ConfigDir)
		if err != nil || len(loaded) != 2 {
			t.Fatalf("expected both servers preserved after cancel, got %d, err=%v", len(loaded), err)
		}
	})

	t.Run("deleting non-current server updates list, clamps cursor, and keeps active server", func(t *testing.T) {
		servers := []context.ServerConfig{
			{ID: "local", Name: "Local", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-local"},
			{ID: "staging", Name: "Staging", JenkinsURL: "https://staging.example.com", Username: "ops", APIToken: "secret-staging"},
		}
		a := newDeleteTestApp(t, servers, "local")
		_, _ = a.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		_, _ = a.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		_, delCmd := a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
		runAllCmds(t, a, delCmd)

		_, confirmCmd := a.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		msgs := runAllCmds(t, a, confirmCmd)

		if _, ok := a.dialog.(*serverselector.Dialog); !ok {
			t.Fatalf("expected selector reopened after deleting non-current server, got %T", a.dialog)
		}
		if a.ctx.ServerConfig == nil || a.ctx.ServerConfig.ID != "local" || a.ctx.Config.LastServerID != "local" {
			t.Fatalf("active server should remain local, got %+v, last=%q", a.ctx.ServerConfig, a.ctx.Config.LastServerID)
		}
		if len(a.ctx.Servers) != 1 || &a.ctx.Servers[0] != a.ctx.ServerConfig {
			t.Fatalf("expected ServerConfig re-pointed into updated Servers slice")
		}
		plain := ansi.Strip(a.dialog.View())
		if strings.Contains(plain, "Staging") || !strings.Contains(findLine(plain, "Local"), "▸") {
			t.Fatalf("expected Staging removed and cursor clamped to Local:\n%s", plain)
		}
		if !containsDeletedToast(msgs, "Staging") {
			t.Fatalf("expected delete confirmation toast in %#v", msgs)
		}
		loaded, err := config.LoadServerConfigs(a.ctx.ConfigDir)
		if err != nil || len(loaded) != 1 || loaded[0].ID != "local" {
			t.Fatalf("unexpected persisted servers: %+v, err=%v", loaded, err)
		}
	})

	t.Run("deleting active server with remaining servers disconnects and reopens selector", func(t *testing.T) {
		servers := []context.ServerConfig{
			{ID: "local", Name: "Local", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-local"},
			{ID: "staging", Name: "Staging", JenkinsURL: "https://staging.example.com", Username: "ops", APIToken: "secret-staging"},
		}
		a := newDeleteTestApp(t, servers, "local")
		_, _ = a.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		_, delCmd := a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
		runAllCmds(t, a, delCmd)

		prompt := ansi.Strip(a.dialog.View())
		if !strings.Contains(prompt, "active server") {
			t.Fatalf("expected active-server warning in confirm prompt:\n%s", prompt)
		}
		_, confirmCmd := a.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		runAllCmds(t, a, confirmCmd)

		if a.ctx.ServerConfig != nil || a.ctx.Jenkins != nil || a.ctx.RunStore != nil || !a.needsServerSelection {
			t.Fatalf("expected active server state cleared after deletion, got cfg=%v jenkins=%v store=%v needs=%v", a.ctx.ServerConfig, a.ctx.Jenkins, a.ctx.RunStore, a.needsServerSelection)
		}
		cfg, err := config.LoadConfig(a.ctx.ConfigDir)
		if err != nil || cfg.LastServerID != "" {
			t.Fatalf("expected last_server_id cleared on disk, got %q, err=%v", cfg.LastServerID, err)
		}
		if _, ok := a.dialog.(*serverselector.Dialog); !ok {
			t.Fatalf("expected server selector reopened, got %T", a.dialog)
		}
		plain := ansi.Strip(a.dialog.View())
		if strings.Contains(plain, "Local") || !strings.Contains(plain, "Staging") || strings.Contains(plain, "current") {
			t.Fatalf("expected only Staging without current badge:\n%s", plain)
		}

		// Dismissing the selector via ctrl+c switches safely to the remaining
		// server instead of calling initJenkinsClient on a nil client.
		closeCmd := a.handleCloseDialog(util.CloseDialogMsg{})
		if closeCmd == nil || a.ctx.ServerConfig == nil || a.ctx.ServerConfig.ID != "staging" || a.ctx.Jenkins == nil {
			t.Fatalf("dismissing selector after active delete did not switch to remaining server: server=%v jenkins=%v", a.ctx.ServerConfig, a.ctx.Jenkins)
		}
	})

	t.Run("deleting last server clears config and opens first-run setup", func(t *testing.T) {
		servers := []context.ServerConfig{
			{ID: "only", Name: "Only", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-only"},
		}
		a := newDeleteTestApp(t, servers, "only")
		_, _ = a.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		_, delCmd := a.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
		runAllCmds(t, a, delCmd)

		prompt := ansi.Strip(a.dialog.View())
		if !strings.Contains(prompt, "last configured server") {
			t.Fatalf("expected last-server warning in confirm prompt:\n%s", prompt)
		}
		_, confirmCmd := a.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		runAllCmds(t, a, confirmCmd)

		if len(a.ctx.Servers) != 0 || a.ctx.ServerConfig != nil || a.ctx.Jenkins != nil || a.ctx.RunStore != nil {
			t.Fatalf("expected all server state cleared after deleting last server")
		}
		loaded, err := config.LoadServerConfigs(a.ctx.ConfigDir)
		if err != nil || len(loaded) != 0 {
			t.Fatalf("expected empty server.json, got %d, err=%v", len(loaded), err)
		}
		cfg, err := config.LoadConfig(a.ctx.ConfigDir)
		if err != nil || cfg.LastServerID != "" {
			t.Fatalf("expected last_server_id cleared, got %q, err=%v", cfg.LastServerID, err)
		}
		setupDlg, ok := a.dialog.(*serversetup.Dialog)
		if !ok {
			t.Fatalf("expected first-run server setup dialog, got %T", a.dialog)
		}
		cancelCmd := a.cancelServerSetup(serversetup.CancelMsg{Dialog: setupDlg})
		if cancelCmd == nil {
			t.Fatal("expected quit command when cancelling setup with 0 servers")
		}
		if _, ok := cancelCmd().(tea.QuitMsg); !ok {
			t.Fatalf("expected tea.QuitMsg, got %T", cancelCmd())
		}
	})
}

func containsDeletedToast(msgs []tea.Msg, name string) bool {
	for _, msg := range msgs {
		if noti, ok := msg.(util.FooterNotiMsg); ok && strings.Contains(noti.Message, name) {
			return true
		}
	}
	return false
}

func findLine(s, substr string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

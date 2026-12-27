package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioServerIdentityLifecycle = "server-identity-lifecycle"
	serverIdentityB                 = "local-b"
	serverIdentityCName             = "Local C"
	serverIdentityC2Name            = "Local C2"
)

var (
	localHomeCrumbRe   = regexp.MustCompile(`Local\s*│\s*[Hh]ome`)
	localBHomeCrumbRe  = regexp.MustCompile(`Local B\s*│\s*[Hh]ome`)
	localC2HomeCrumbRe = regexp.MustCompile(`Local C2\s*│\s*[Hh]ome`)
)

func registerServerIdentityScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioServerIdentityLifecycle,
		Routes: []string{
			"server-selector/startup-picker",
			"home-theme-help/start-from-picker",
			"home-theme-help/start-remembered-server",
			"server-selector/switch-key",
			"server-selector/switch-palette",
			"server-selector/add",
			"server-selector/edit",
			"server-selector/delete",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Startup server picker with two disposable identities, switching by shortcut and palette, favorites/My Runs isolation, add/edit/delete confirmation, and remembered restart",
		Run:         runServerIdentityLifecycle,
	})
}

func runServerIdentityLifecycle(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithSecondServer(true))
	if err != nil {
		return err
	}
	if up.State != "server-picker" {
		return fmt.Errorf("expected initial state %q, got %q", "server-picker", up.State)
	}
	sess := sc.Session()
	if err := verifyStartupServerPicker(ctx, sess); err != nil {
		return err
	}
	if err := selectInitialServerLocal(ctx, sc, sess); err != nil {
		return err
	}
	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + favoritesJobURLPath
	if err := seedFavoriteOnLocal(ctx, sess, jobURL); err != nil {
		return err
	}
	if err := switchToLocalBViaShortcut(ctx, sc, sess); err != nil {
		return err
	}
	if err := verifyServerScopeIsolation(ctx, sess, jobURL); err != nil {
		return err
	}
	if err := openPickerViaPalette(ctx, sess); err != nil {
		return err
	}
	if err := addEditDeleteDisposableServer(ctx, sc, sess); err != nil {
		return err
	}
	return verifyRememberedServerRestart(ctx, sc, sess)
}

func verifyStartupServerPicker(ctx context.Context, sess DriverSession) error {
	if err := mustWait(ctx, sess, "verifying startup server picker",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local"),
		driver.Present("Local B"),
		driver.Absent("current"),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Jenkins server", "2 servers", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	return snap(ctx, sess, "server-startup-picker")
}

func selectInitialServerLocal(ctx context.Context, sc *ScenarioContext, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("selecting Local from startup picker: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Jenkins server"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for startup server picker to close: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localHomeCrumbRe); err != nil {
		return err
	}
	return assertLastServerID(sess.HomeDir(), favoritesServerID)
}

func seedFavoriteOnLocal(ctx context.Context, sess DriverSession, jobURL string) error {
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("favoriting mobile-app on Local: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for favorite added toast",
		driver.FooterRegion(), driver.Present("Added to favorites")); err != nil {
		return err
	}
	return verifyFavoriteDBRow(ctx, sess, favoritesServerID, jobURL, "job")
}

func switchToLocalBViaShortcut(ctx context.Context, sc *ScenarioContext, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("opening server selector with Ctrl+S: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local is marked current",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local"),
		driver.Present("current"),
		driver.Present("Local B"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "server-switch-shortcut"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "Enter"); err != nil {
		return fmt.Errorf("switching to Local B: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Jenkins server"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for server selector to close: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localBHomeCrumbRe); err != nil {
		return err
	}
	return assertLastServerID(sess.HomeDir(), serverIdentityB)
}

func verifyServerScopeIsolation(ctx context.Context, sess DriverSession, jobURL string) error {
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites on Local B: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local B has no leaked favorites",
		driver.DialogRegion("Favorites"),
		driver.Present("No saved favorites"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "server-scope-favorites-empty"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites on Local B: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Favorites"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites dialog to close: %w", err)
	}
	// Confirm database still only holds the Local favorite.
	if err := verifyFavoriteDBRow(ctx, sess, favoritesServerID, jobURL, "job"); err != nil {
		return err
	}

	// Open My Runs on Local B and confirm no runs leak into it.
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs on Local B: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local B My Runs is empty",
		driver.PaneRegion("runs"),
		driver.Present("No runs yet"),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "server-scope-myruns-empty")
}

func openPickerViaPalette(ctx context.Context, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening command palette: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for command palette",
		driver.DialogRegion("Command Palette"),
		driver.Present("Switch Server"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "Switch Server"); err != nil {
		return fmt.Errorf("filtering command palette for Switch Server: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Switch Server command match",
		driver.DialogRegion("Command Palette"),
		driver.Selected("Switch Server"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching Switch Server from palette: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying server selector opened from palette",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local B"),
		driver.Present("current"),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "server-switch-palette")
}

func addEditDeleteDisposableServer(ctx context.Context, sc *ScenarioContext, sess DriverSession) error {
	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}
	// Add third identity from the picker.
	if err := sess.SendKeys(ctx, "a"); err != nil {
		return fmt.Errorf("opening server setup from picker: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Set up Jenkins server dialog",
		driver.DialogRegion("Set up Jenkins server"),
		driver.Present("Name"),
		driver.Present("API token"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, serverIdentityCName); err != nil {
		return fmt.Errorf("typing server name: %w", err)
	}
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("advancing to URL field: %w", err)
	}
	if err := sess.Type(ctx, sc.Env.JenkinsURL); err != nil {
		return fmt.Errorf("typing server URL: %w", err)
	}
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("advancing to Username field: %w", err)
	}
	if err := sess.Type(ctx, user); err != nil {
		return fmt.Errorf("typing server username: %w", err)
	}
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("advancing to API token field: %w", err)
	}
	if err := sc.TypeDisposableToken(ctx); err != nil {
		return fmt.Errorf("typing disposable server token: %w", err)
	}
	if err := snap(ctx, sess, "server-add-form"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting new server form: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Set up Jenkins server"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for server setup dialog to close after add: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, regexp.MustCompile(regexp.QuoteMeta(serverIdentityCName)+`\s*│\s*home`)); err != nil {
		return err
	}

	// Reopen picker, move to Local C (row 3), edit it without leaking stored token.
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("reopening server picker after add: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying added server in picker",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present(serverIdentityCName),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Jenkins server", "3 servers", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "j", "e"); err != nil {
		return fmt.Errorf("opening edit dialog for Local C: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Edit Jenkins server dialog hides stored token",
		driver.DialogRegion("Edit Jenkins server"),
		driver.Present(serverIdentityCName),
		driver.Present("**.."),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-u"); err != nil {
		return fmt.Errorf("clearing server name for edit: %w", err)
	}
	if err := sess.Type(ctx, serverIdentityC2Name); err != nil {
		return fmt.Errorf("typing edited server name: %w", err)
	}
	if err := snap(ctx, sess, "server-edit-form"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("saving edited server: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Edit Jenkins server"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for edit dialog to close: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localC2HomeCrumbRe); err != nil {
		return err
	}

	// Reopen picker, delete Local C2: first cancel on safe default No, then confirm y.
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("reopening server picker before delete: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying edited server name in picker",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present(serverIdentityC2Name),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Jenkins server", "3 servers", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "j", "d"); err != nil {
		return fmt.Errorf("opening delete confirmation for Local C2: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying delete confirmation defaults to No",
		driver.DialogRegion("Confirm"),
		driver.Present(fmt.Sprintf(`Delete active server %q?`, serverIdentityC2Name)),
		driver.HasStyle("No", driver.StyleMatcher{Emphasis: driver.EmphasisBold}),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "server-delete-confirm"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("cancelling server delete: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying cancelled delete keeps Local C2",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present(serverIdentityC2Name),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Jenkins server", "3 servers", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "d"); err != nil {
		return fmt.Errorf("reopening delete confirmation: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for delete confirmation before accept",
		driver.DialogRegion("Confirm"),
		driver.Present(fmt.Sprintf(`Delete active server %q?`, serverIdentityC2Name)),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return fmt.Errorf("confirming delete of Local C2: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying delete toast in footer",
		driver.FooterRegion(),
		driver.Present(fmt.Sprintf(`Deleted server %q`, serverIdentityC2Name)),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying picker shows 2 remaining servers",
		driver.DialogRegion("Select Jenkins server"),
		driver.Absent(serverIdentityC2Name),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Jenkins server", "2 servers", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := snap(ctx, sess, "server-deleted"); err != nil {
		return err
	}
	// Select Local B so we can prove remembered startup next.
	if err := sess.SendKeys(ctx, "j", "Enter"); err != nil {
		return fmt.Errorf("selecting Local B after delete: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Jenkins server"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for picker to close after delete: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localBHomeCrumbRe); err != nil {
		return err
	}
	return assertLastServerID(sess.HomeDir(), serverIdentityB)
}

func verifyRememberedServerRestart(ctx context.Context, sc *ScenarioContext, sess DriverSession) error {
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected remembered restart state %q (no picker), got %q", "home", restarted.State)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localBHomeCrumbRe); err != nil {
		return fmt.Errorf("after remembered restart: %w", err)
	}
	if err := assertLastServerID(sess.HomeDir(), serverIdentityB); err != nil {
		return err
	}
	// Favorites must still be empty on Local B after restart.
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites on Local B after restart: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local B Favorites remains empty after restart",
		driver.DialogRegion("Favorites"),
		driver.Present("No saved favorites"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites after restart: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Favorites"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites dialog to close after restart: %w", err)
	}
	// Switch back to Local and verify its favorite is still intact.
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("reopening picker to return to Local: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for picker before switching back to Local",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("switching back to Local: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localHomeCrumbRe); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites on Local after restart: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local favorite survived switch and restart",
		driver.DialogRegion("Favorites"),
		driver.Present(favoritesJobName),
	); err != nil {
		return err
	}
	return waitDialogRightMeta(ctx, sess, "Favorites", "1 item", driver.DefaultWaitTimeout)
}

func assertHomeScreenForIdentity(ctx context.Context, sc *ScenarioContext, crumbRe *regexp.Regexp) error {
	if _, err := sc.Session().Wait(ctx, regexp.MustCompile(`Jenkins\s+`+regexp.QuoteMeta(sc.Env.JenkinsVersion)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home screen did not show Jenkins version %q: %w", sc.Env.JenkinsVersion, err)
	}
	if _, err := sc.Session().WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home breadcrumb did not match %s: %w", crumbRe, err)
	}
	return nil
}

func assertLastServerID(homeDir, want string) error {
	got, err := readConfigLastServerID(homeDir)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("expected config.json last_server_id %q, got %q", want, got)
	}
	return nil
}

func readConfigLastServerID(homeDir string) (string, error) {
	cfgPath := filepath.Join(homeDir, ".config", "JenkTui", "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", fmt.Errorf("reading isolated config.json (%s): %w", cfgPath, err)
	}
	got, err := parseConfigLastServerID(raw)
	if err != nil {
		return "", fmt.Errorf("parsing isolated config.json (%s): %w", cfgPath, err)
	}
	return got, nil
}

func parseConfigLastServerID(raw []byte) (string, error) {
	var parsed struct {
		LastServerID string `json:"last_server_id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	return parsed.LastServerID, nil
}

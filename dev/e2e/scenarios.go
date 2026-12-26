package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioHomeAuthenticated = "home-authenticated"
	scenarioHomeRestartState  = "home-restart-state"
)

var (
	selectThemeRe   = regexp.MustCompile(`Select Theme`)
	activeGruvboxRe = regexp.MustCompile(`●\s+Gruvbox`)
)

// registerDefaultScenarios registers all E2E scenarios available to `task test:e2e`.
// Adding a new scenario requires registering one entry here (and adding its Run
// function in this package) with a stable ID, suite, seed profile, and description.
func registerDefaultScenarios(reg *Registry) {
	reg.MustRegister(Scenario{
		ID:          scenarioHomeAuthenticated,
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Authenticated user reaches home screen with connected server URL, Jenkins version, home breadcrumb, and clean isolated state",
		Run:         runHomeAuthenticated,
	})
	reg.MustRegister(Scenario{
		ID:          scenarioHomeRestartState,
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Explicit restart launches a fresh process while retaining only this scenario's isolated config and database state",
		Run:         runHomeRestartState,
	})
}

func runHomeAuthenticated(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}

	up, err := sc.Start(ctx)
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}

	// Verify fresh isolated config.json did not inherit state from any other scenario.
	theme, err := readConfigTheme(sc.Session().HomeDir())
	if err != nil {
		return err
	}
	if theme == "Gruvbox" {
		return fmt.Errorf("isolated config.json unexpectedly inherited theme %q from another scenario", theme)
	}

	// Verify fresh isolated SQLite database is present and queryable in this scenario's HOME.
	if _, err := sc.Session().QueryDB(ctx, "SELECT count(*) AS cnt FROM favorites"); err != nil {
		return fmt.Errorf("querying isolated runs.db: %w", err)
	}

	return nil
}

func runHomeRestartState(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}

	up, err := sc.Start(ctx)
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	pidBefore, err := sc.Session().PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading initial process PID: %w", err)
	}

	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}

	if _, err := sc.Session().QueryDB(ctx, "SELECT count(*) AS cnt FROM favorites"); err != nil {
		return fmt.Errorf("querying isolated runs.db before restart: %w", err)
	}

	// Persist a real user-driven setting (theme -> Gruvbox) into this scenario's HOME.
	if err := sc.Session().SendKeys(ctx, "C-t"); err != nil {
		return fmt.Errorf("opening theme selector: %w", err)
	}
	if _, err := sc.Session().Wait(ctx, selectThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for theme selector: %w", err)
	}
	if err := sc.Session().SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("selecting next theme: %w", err)
	}
	if err := sc.Session().SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("confirming theme selection: %w", err)
	}
	if _, err := sc.WaitUntilAbsent(ctx, selectThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for theme selector to close: %w", err)
	}

	themeBefore, err := readConfigTheme(sc.Session().HomeDir())
	if err != nil {
		return err
	}
	if themeBefore != "Gruvbox" {
		return fmt.Errorf("expected saved theme %q before restart, got %q", "Gruvbox", themeBefore)
	}

	// Explicitly restart within this scenario while retaining only this scenario's state.
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected post-restart state %q, got %q", "home", restarted.State)
	}

	pidAfter, err := sc.Session().PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading post-restart process PID: %w", err)
	}
	if pidAfter == pidBefore {
		return fmt.Errorf("restart did not launch a fresh process (PID remained %d)", pidAfter)
	}

	if err := assertHomeScreen(ctx, sc); err != nil {
		return fmt.Errorf("after restart: %w", err)
	}

	themeAfter, err := readConfigTheme(sc.Session().HomeDir())
	if err != nil {
		return err
	}
	if themeAfter != "Gruvbox" {
		return fmt.Errorf("expected retained theme %q after restart, got %q", "Gruvbox", themeAfter)
	}

	// Confirm the restarted app loaded the retained theme in the real UI.
	if err := sc.Session().SendKeys(ctx, "C-t"); err != nil {
		return fmt.Errorf("reopening theme selector after restart: %w", err)
	}
	if _, err := sc.Session().Wait(ctx, selectThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for theme selector after restart: %w", err)
	}
	if _, err := sc.Session().Wait(ctx, activeGruvboxRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("expected active Gruvbox theme marker after restart: %w", err)
	}
	if _, err := sc.Session().Snap(ctx, "theme-retained"); err != nil {
		return fmt.Errorf("capturing theme-retained snap: %w", err)
	}
	if err := sc.Session().SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing theme selector after restart: %w", err)
	}
	if _, err := sc.WaitUntilAbsent(ctx, selectThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for theme selector to close after restart: %w", err)
	}

	if _, err := sc.Session().QueryDB(ctx, "SELECT count(*) AS cnt FROM favorites"); err != nil {
		return fmt.Errorf("querying retained runs.db after restart: %w", err)
	}

	return nil
}

// assertHomeScreen verifies the actual connected server URL, actual Jenkins
// version (from dev/smoke provenance), and home footer breadcrumb.
func assertHomeScreen(ctx context.Context, sc *ScenarioContext) error {
	if sc.Env.JenkinsURL == "" {
		return fmt.Errorf("missing expected JenkinsURL in environment info")
	}
	if sc.Env.JenkinsVersion == "" {
		return fmt.Errorf("missing expected JenkinsVersion in environment info")
	}
	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}

	serverRe := regexp.MustCompile(`Server\s+` + regexp.QuoteMeta(sc.Env.JenkinsURL))
	if _, err := sc.Session().Wait(ctx, serverRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home screen did not show connected server URL %q: %w", sc.Env.JenkinsURL, err)
	}

	versionRe := regexp.MustCompile(`Jenkins\s+` + regexp.QuoteMeta(sc.Env.JenkinsVersion))
	if _, err := sc.Session().Wait(ctx, versionRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home screen did not show connected Jenkins version %q: %w", sc.Env.JenkinsVersion, err)
	}

	crumbRe := regexp.MustCompile(regexp.QuoteMeta(user) + `.*Local.*home`)
	if _, err := sc.Session().WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("footer breadcrumb did not show authenticated home route for %q: %w", user, err)
	}

	return nil
}

func readConfigTheme(homeDir string) (string, error) {
	cfgPath := filepath.Join(homeDir, ".config", "JenkTui", "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", fmt.Errorf("reading isolated config.json (%s): %w", cfgPath, err)
	}
	var parsed struct {
		Theme string `json:"theme"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("parsing isolated config.json (%s): %w", cfgPath, err)
	}
	return parsed.Theme, nil
}

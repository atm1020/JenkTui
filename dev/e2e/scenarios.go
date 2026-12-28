package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioHomeAuthenticated  = "home-authenticated"
	scenarioHomeRestartState   = "home-restart-state"
	scenarioFavoritesLifecycle = "favorites-lifecycle"
	scenarioSearchJobBuildLog  = "search-job-build-log"
)

var (
	selectThemeRe   = regexp.MustCompile(`Select Theme`)
	activeGruvboxRe = regexp.MustCompile(`●\s+Gruvbox`)
)

// registerDefaultScenarios registers all E2E scenarios available to `task test:e2e`.
// Adding a new scenario requires registering one entry here (and adding its Run
// function in this package) with a stable ID, suite, seed profile, and description.
func registerDefaultScenarios(reg *Registry) error {
	for _, sc := range []Scenario{{
		ID:          scenarioHomeAuthenticated,
		Routes:      []string{"home-theme-help/start-single-server"},
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Authenticated user reaches home screen with connected server URL, Jenkins version, home breadcrumb, and clean isolated state",
		Run:         runHomeAuthenticated,
	}, {
		ID:          scenarioHomeRestartState,
		Routes:      []string{"home-theme-help/theme-key", "home-theme-help/theme-restart"},
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Explicit restart launches a fresh process while retaining only this scenario's isolated config and database state",
		Run:         runHomeRestartState,
	}, {
		ID: scenarioFavoritesLifecycle,
		Routes: []string{
			"favorites/open-key", "favorites/add-from-job", "favorites/focus-results", "favorites/filter",
			"favorites/restart", "favorites/remove-from-picker", "search-and-browse/open-key",
			"search-and-browse/query-job", "job-and-build/job-from-search",
		},
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Favorites entry point (f): start empty, find mobile-app via Global Search, add favorite, verify toast/bookmark/picker/overlay/SQLite/restart/removal",
		Run:         runFavoritesLifecycle,
	}, {
		ID: scenarioSearchJobBuildLog,
		Routes: []string{
			"search-and-browse/open-key", "search-and-browse/query-job", "job-and-build/job-from-search",
			"job-and-build/build-from-job", "job-and-build/build-select-stage", "log-viewer/full-from-build",
			"log-viewer/search", "log-viewer/unzoom-from-log", "job-and-build/job-from-build-back",
			"home-theme-help/return-home",
		},
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Global Search to exact mobile-app job, build details and selected stage pane, console log verified against Jenkins, and back navigation",
		Run:         runSearchJobBuildLog,
	}, {
		ID: "trigger-my-runs",
		Routes: []string{
			"search-and-browse/open-key", "search-and-browse/query-job", "job-and-build/job-from-search",
			"trigger-and-my-runs/trigger-from-job", "trigger-and-my-runs/my-runs-key", "trigger-and-my-runs/my-runs-trigger-feedback",
		},
		Suite:       DefaultSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Cancel the default trigger, confirm once, follow the correlated build in My Runs and SQLite, then verify the row's re-trigger feedback without submitting again",
		Run:         runTriggerMyRuns,
	}, {
		ID: scenarioSearchShortcutsPaletteScope,
		Routes: []string{
			"search-and-browse/open-palette", "search-and-browse/query-folder", "search-and-browse/scope-to-jenkins",
			"favorites/open-key", "favorites/open-palette", "favorites/open-scope-switch",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Direct shortcuts, command palette entry points, scope switching with preserved queries, Ctrl+R clear, empty results, focus toggle, and selection without accidental navigation",
		Exception: &ScenarioException{
			Issue:   "ATM-71",
			Reason:  "Global Search folder hits currently render generic \"Item\" instead of \"Folder\" when Jenkins suggestion API omits class/group metadata",
			Expires: "2027-01-31",
			Failure: &ExpectedAssertion{
				Check:  searchFolderLabelCheckID,
				Region: `dialog("Global Search")`,
				Clause: `present(/\bFolder\s*$/)`,
			},
		},
		Run: runSearchShortcutsPaletteScope,
	}, {
		ID: scenarioFolderNestedNavigation,
		Routes: []string{
			"search-and-browse/folder-from-search", "search-and-browse/filter-folder",
			"search-and-browse/folder-from-folder", "job-and-build/job-from-folder",
			"search-and-browse/forward",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Open DevTeam folder, filter and clear, navigate nested Frontend folder and mobile-app child job, verify back/forward and ready-vs-loading/error checks",
		Exception: &ScenarioException{
			Issue:   "ATM-70",
			Reason:  "Single-item folder panes currently render \"1 items\" instead of \"1 item\" in src/ui/components/folder/folder.go",
			Expires: "2027-01-31",
			Failure: &ExpectedAssertion{
				Check:  folderSingleItemCheckID,
				Region: "screen",
				Clause: `present(/─\s+1 item\s+─╮/)`,
			},
		},
		Run: runFolderNestedNavigation,
	}, {
		ID: scenarioFavoritesFolderAndJob,
		Routes: []string{
			"favorites/remove-from-job", "favorites/toggle-from-folder",
			"favorites/open-result", "favorites/history-job", "favorites/history-container",
			"search-and-browse/folder-from-favorites", "job-and-build/job-from-favorites",
			"trigger-and-my-runs/my-runs-from-favorites",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Favorite a folder and job, toggle off in place, verify type icons/alignment/SQLite rows, filter, container history warning, job history navigation, open both kinds, and remove folder",
		Run:         runFavoritesFolderAndJob,
	}} {
		if err := reg.Register(sc); err != nil {
			return err
		}
	}
	registerReplayBuild(reg)
	if err := registerHomeLayoutScenarios(reg); err != nil {
		return err
	}
	if err := registerThemeScenarios(reg); err != nil {
		return err
	}
	if err := registerHelpPaletteScenarios(reg); err != nil {
		return err
	}
	if err := registerJobBuildNavScenarios(reg); err != nil {
		return err
	}
	if err := registerParallelBuildScenarios(reg); err != nil {
		return err
	}
	if err := registerJobStatesScenarios(reg); err != nil {
		return err
	}
	if err := registerLogScopeScenarios(reg); err != nil {
		return err
	}
	if err := registerLogNavScenarios(reg); err != nil {
		return err
	}
	if err := registerLogModesScenarios(reg); err != nil {
		return err
	}
	if err := registerParamBuildScenarios(reg); err != nil {
		return err
	}
	if err := registerBuildReplayScenarios(reg); err != nil {
		return err
	}
	if err := registerBuildCancelScenarios(reg); err != nil {
		return err
	}
	if err := registerBuildArtifactsScenarios(reg); err != nil {
		return err
	}
	if err := registerServerIdentityScenarios(reg); err != nil {
		return err
	}
	if err := registerMyRunsScenarios(reg); err != nil {
		return err
	}
	if err := registerMyRunsActorScenarios(reg); err != nil {
		return err
	}
	if err := registerStoreSchemaScenarios(reg); err != nil {
		return err
	}
	if err := registerCompletionScenarios(reg); err != nil {
		return err
	}
	if err := registerErrorDetailsScenarios(reg); err != nil {
		return err
	}
	if err := registerCrumbPreflightScenarios(reg); err != nil {
		return err
	}
	return nil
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

	// Verify fresh isolated config.json uses the application's default theme.
	const defaultTheme = "GitHub Dark"
	rawTheme, err := readConfigTheme(sc.Session().HomeDir())
	if err != nil {
		return err
	}
	if rawTheme != "" && rawTheme != defaultTheme {
		return fmt.Errorf("expected fresh isolated config.json theme to be unset or default %q, got %q", defaultTheme, rawTheme)
	}
	// Observe the effective default from the UI, not the app's config loader.
	if err := sc.Session().SendKeys(ctx, "C-t"); err != nil {
		return err
	}
	if err := mustWait(ctx, sc.Session(), "waiting for the default theme", driver.DialogRegion("Select Theme"),
		driver.Present("● "+defaultTheme)); err != nil {
		return err
	}
	if err := sc.Session().SendKeys(ctx, "C-c"); err != nil {
		return err
	}
	if _, err := sc.WaitUntilAbsent(ctx, selectThemeRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}

	// Verify fresh isolated SQLite database has zero rows in favorites and run tables.
	for _, table := range []string{"favorites", "runs", "trigger_intents", "completion_outbox"} {
		if err := assertTableRowCount(ctx, sc.Session(), table, 0); err != nil {
			return err
		}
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

func assertTableRowCount(ctx context.Context, sess DriverSession, table string, want int) error {
	out, err := sess.QueryDB(ctx, fmt.Sprintf("SELECT count(*) AS cnt FROM %s", table))
	if err != nil {
		return fmt.Errorf("querying isolated runs.db table %s: %w", table, err)
	}
	got, err := parseCountQueryOutput(out)
	if err != nil {
		return fmt.Errorf("parsing row count for table %s (%q): %w", table, strings.TrimSpace(out), err)
	}
	if got != want {
		return fmt.Errorf("expected %d rows in isolated runs.db table %s, got %d", want, table, got)
	}
	return nil
}

func parseCountQueryOutput(out string) (int, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 {
		return 0, fmt.Errorf("expected header, separator, and count row, got %d line(s)", len(lines))
	}
	val := strings.TrimSpace(lines[len(lines)-1])
	return strconv.Atoi(val)
}

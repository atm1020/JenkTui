package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioMyRunsControls = "my-runs-controls"
	webappJobDisplay       = "DevTeam  Frontend  webapp-build"
	myRunsWaitTimeout      = 90 * time.Second
)

var (
	orderDurDescRe   = regexp.MustCompile(`Order: Duration ↓`)
	orderDurAscRe    = regexp.MustCompile(`Order: Duration ↑`)
	orderStatusAscRe = regexp.MustCompile(`Order: Status ↑`)
)

func registerMyRunsScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioMyRunsControls,
		Routes: []string{
			"trigger-and-my-runs/my-runs-key",
			"trigger-and-my-runs/my-runs-palette",
			"trigger-and-my-runs/my-runs-from-favorites",
			"trigger-and-my-runs/my-runs-filter",
			"trigger-and-my-runs/my-runs-sort",
			"trigger-and-my-runs/my-runs-delete",
			"job-and-build/job-from-my-runs",
			"job-and-build/build-from-my-runs",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "My Runs entry points (m, palette, Favorites r), server isolation with real runs, navigation (Enter build, Ctrl+J job), filter (/ and t, R reset), sort (s/S), immediate delete, and reload persistence correlated with SQLite and Jenkins",
		Exception: &ScenarioException{
			Issue:   "ATM-64",
			Reason:  "Blocked by known router double-eviction defect (src/ui/router/router.go:58): post-restart doctor reports 'router bug: evicting view that is still in backStack evicted=myruns'",
			Expires: "2027-01-31",
		},
		Run: runMyRunsControls,
	})
}

func runMyRunsControls(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithSecondServer(true), WithConfigJSON(`{"last_server_id":"local","poll_interval":2}`))
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q with remembered local server, got %q", "home", up.State)
	}
	sess := sc.Session()

	// Trigger two distinct jobs from the UI so My Runs holds two real correlated runs.
	mobileNum, err := triggerJobAndTrack(ctx, sc, sess, favoritesJobPath, favoritesJobURLPath, triggerJobCrumb, "mobile-app")
	if err != nil {
		return fmt.Errorf("triggering mobile-app: %w", err)
	}
	// Favorite webapp-build so we can also prove Favorites -> r entry point.
	webappNum, err := triggerJobAndFavorite(ctx, sc, sess)
	if err != nil {
		return fmt.Errorf("triggering webapp-build: %w", err)
	}

	// Wait for both runs to finish in My Runs (opened unfiltered via palette from home).
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back to mobile-app: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, triggerJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for mobile-app breadcrumb after back: %w", err)
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back to home: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localHomeCrumbRe); err != nil {
		return err
	}
	if err := openMyRunsViaPalette(ctx, sess); err != nil {
		return err
	}
	if err := waitMyRunsSuccessRow(ctx, sess, triggerJobDisplay, mobileNum); err != nil {
		return err
	}
	if err := waitMyRunsSuccessRow(ctx, sess, webappJobDisplay, webappNum); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-two-runs"); err != nil {
		return err
	}
	if err := verifyMyRunsDBAndJenkins(ctx, sc, sess, mobileNum, webappNum); err != nil {
		return err
	}

	// Prove real run history does not leak to Local B.
	if err := verifyRunHistoryIsolatedOnLocalB(ctx, sc, sess); err != nil {
		return err
	}

	// Entry point: Favorites f -> r opens My Runs pre-filtered to webapp-build.
	if err := verifyMyRunsFromFavorites(ctx, sess, webappNum); err != nil {
		return err
	}

	// Entry point: m from mobile-app job opens My Runs pre-filtered to mobile-app.
	if err := verifyMyRunsFromJob(ctx, sess, mobileNum); err != nil {
		return err
	}

	// Filter (/ name, t status, R reset) and Sort (s/S).
	if err := verifyMyRunsFilterAndSort(ctx, sess, mobileNum, webappNum); err != nil {
		return err
	}

	// Navigation: Enter -> Build page, back, Ctrl+J -> Job page.
	if err := verifyMyRunsNavigation(ctx, sess, webappNum); err != nil {
		return err
	}

	// Delete selected row immediately and verify reload persistence after restart.
	return verifyMyRunsDeleteAndReload(ctx, sc, sess, mobileNum, webappNum)
}

func triggerJobAndTrack(ctx context.Context, sc *ScenarioContext, sess DriverSession, jobPath, jobURLPath string, crumbRe *regexp.Regexp, shortName string) (int64, error) {
	if err := openMyRunsSearchJob(ctx, sess, shortName, jobPath); err != nil {
		return 0, err
	}
	if _, err := sess.WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return 0, fmt.Errorf("waiting for %s breadcrumb: %w", shortName, err)
	}
	job, err := observeNamedJob(ctx, sess, jobURLPath)
	if err != nil {
		return 0, err
	}
	if err := sess.SendKeys(ctx, "C-b"); err != nil {
		return 0, fmt.Errorf("opening trigger confirm for %s: %w", shortName, err)
	}
	if err := mustWait(ctx, sess, "waiting for trigger confirmation",
		driver.DialogRegion("Confirm"),
		driver.Present(fmt.Sprintf("Are you sure you want to trigger a new build for %s?", shortName)),
	); err != nil {
		return 0, err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return 0, fmt.Errorf("confirming trigger for %s: %w", shortName, err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return 0, fmt.Errorf("waiting for trigger confirm to close for %s: %w", shortName, err)
	}
	if err := mustWait(ctx, sess, "waiting for trigger toast",
		driver.FooterRegion(),
		driver.Present("Build triggered, polling started"),
	); err != nil {
		return 0, err
	}
	return job.NextBuildNumber, nil
}

func triggerJobAndFavorite(ctx context.Context, sc *ScenarioContext, sess DriverSession) (int64, error) {
	num, err := triggerJobAndTrack(ctx, sc, sess, webappJobPath, webappJobURLPath, webappJobCrumbRe, webappJobName)
	if err != nil {
		return 0, err
	}
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return 0, fmt.Errorf("favoriting webapp-build: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for webapp-build favorite toast",
		driver.FooterRegion(),
		driver.Present("Added to favorites"),
	); err != nil {
		return 0, err
	}
	return num, nil
}

func openMyRunsSearchJob(ctx context.Context, sess DriverSession, query, fullPath string) error {
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening global search: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for global search",
		driver.DialogRegion("Global Search"),
		driver.Present("Jenkins"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing global search: %w", err)
	}
	if err := sess.Type(ctx, query); err != nil {
		return fmt.Errorf("typing global search query %q: %w", query, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting global search query %q: %w", query, err)
	}
	if err := waitDialogRightMeta(ctx, sess, "Global Search", "1 item", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying search result",
		driver.DialogRegion("Global Search"),
		driver.Present(query),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening search result %s: %w", fullPath, err)
	}
	return sess.WaitRegionGone(ctx, driver.DialogRegion("Global Search"), driver.DefaultWaitTimeout)
}

func observeNamedJob(ctx context.Context, sess DriverSession, jobURLPath string) (triggerJob, error) {
	var job triggerJob
	body, err := sess.Jenkins(ctx, strings.TrimRight(jobURLPath, "/")+"/api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]")
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(body, &job); err != nil {
		return job, err
	}
	return job, nil
}

func openMyRunsViaPalette(ctx context.Context, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening command palette: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for command palette",
		driver.DialogRegion("Command Palette"),
		driver.Present("My Runs"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "My Runs"); err != nil {
		return fmt.Errorf("filtering palette for My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying My Runs selected in palette",
		driver.DialogRegion("Command Palette"),
		driver.Selected("My Runs"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching My Runs from palette: %w", err)
	}
	return mustWait(ctx, sess, "waiting for Local My Runs footer",
		driver.FooterRegion(),
		driver.PresentRegex(localMyRuns),
	)
}

func myRunsJobRowPattern(display string, number int64, label string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d[[:blank:]]+\S+[[:blank:]]+%s\b`,
		regexp.QuoteMeta(display), number, regexp.QuoteMeta(label)))
}

func waitMyRunsSuccessRow(ctx context.Context, sess DriverSession, display string, number int64) error {
	return mustWaitTimeout(ctx, sess, fmt.Sprintf("waiting for %s #%d Success", display, number),
		myRunsWaitTimeout,
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(display, number, "Success")),
	)
}

func mustWaitTimeout(ctx context.Context, sess DriverSession, what string, timeout time.Duration, region driver.RegionSpec, clauses ...driver.Clause) error {
	if _, err := sess.WaitAssert(ctx, driver.CheckSpec{Region: region, Clauses: clauses}, timeout); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func queryActorRunRows(ctx context.Context, sess DriverSession, orderBy string) ([]actorRunRow, error) {
	query := fmt.Sprintf(`SELECT json_group_array(json_object(
		'job', job_name, 'server', server_id, 'build', build_id, 'status', status, 'actor', actor
	)) AS rows FROM (SELECT job_name, server_id, build_id, status, actor FROM runs ORDER BY %s)`, orderBy)
	out, err := sess.QueryDB(ctx, query)
	if err != nil {
		return nil, err
	}
	return decodeActorRunRows(out)
}

func verifyMyRunsDBAndJenkins(ctx context.Context, sc *ScenarioContext, sess DriverSession, mobileNum, webappNum int64) error {
	rows, err := queryActorRunRows(ctx, sess, "build_id")
	if err != nil {
		return err
	}
	if len(rows) != 2 {
		return fmt.Errorf("expected 2 persisted runs, got %d: %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.Server != favoritesServerID || r.Actor != "human" || r.Status != "SUCCESS" {
			return fmt.Errorf("unexpected persisted run row: %+v", r)
		}
	}
	// Correlate with Jenkins read-only API.
	mJob, err := observeNamedJob(ctx, sess, favoritesJobURLPath)
	if err != nil {
		return err
	}
	if err := assertBuildSuccessOnJenkins(mJob, mobileNum); err != nil {
		return err
	}
	wJob, err := observeNamedJob(ctx, sess, webappJobURLPath)
	if err != nil {
		return err
	}
	return assertBuildSuccessOnJenkins(wJob, webappNum)
}

type actorRunRow struct {
	Job    string `json:"job"`
	Server string `json:"server"`
	Build  string `json:"build"`
	Status string `json:"status"`
	Actor  string `json:"actor"`
}

func decodeActorRunRows(out string) ([]actorRunRow, error) {
	parts := strings.SplitN(out, "\n", 3)
	if len(parts) != 3 {
		return nil, fmt.Errorf("expected JSON cell in SQLite output: %q", out)
	}
	var rows []actorRunRow
	if err := json.Unmarshal([]byte(parts[2]), &rows); err != nil {
		return nil, fmt.Errorf("decoding runs rows: %w", err)
	}
	return rows, nil
}

func assertBuildSuccessOnJenkins(job triggerJob, number int64) error {
	for _, b := range job.Builds {
		if b.Number == number {
			if b.Result != "SUCCESS" || b.Building {
				return fmt.Errorf("expected Jenkins build %s #%d to be SUCCESS, got %+v", job.FullName, number, b)
			}
			return nil
		}
	}
	return fmt.Errorf("Jenkins build %s #%d not found in %+v", job.FullName, number, job.Builds)
}

func verifyRunHistoryIsolatedOnLocalB(ctx context.Context, sc *ScenarioContext, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("opening server picker: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for server picker",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local B"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "Enter"); err != nil {
		return fmt.Errorf("switching to Local B: %w", err)
	}
	if err := assertHomeScreenForIdentity(ctx, sc, localBHomeCrumbRe); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs on Local B: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Local run history does not leak to Local B",
		driver.PaneRegion("runs"),
		driver.Present("No runs yet"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-local-b-empty"); err != nil {
		return err
	}
	// Switch back to Local.
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("reopening server picker: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for server picker to return to Local",
		driver.DialogRegion("Select Jenkins server"),
		driver.Present("Local"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("switching back to Local: %w", err)
	}
	return assertHomeScreenForIdentity(ctx, sc, localHomeCrumbRe)
}

func verifyMyRunsFromFavorites(ctx context.Context, sess DriverSession, webappNum int64) error {
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Favorites with webapp-build",
		driver.DialogRegion("Favorites"),
		driver.Present(webappJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing Favorites results: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying webapp-build selected in Favorites",
		driver.DialogRegion("Favorites"),
		driver.Selected(webappJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("opening My Runs from Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Favorites My Runs pre-filtered to webapp-build",
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(webappJobDisplay, webappNum, "Success")),
		driver.Absent(favoritesJobName),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "my-runs-from-favorites")
}

func verifyMyRunsFromJob(ctx context.Context, sess DriverSession, mobileNum int64) error {
	if err := openMyRunsSearchJob(ctx, sess, favoritesJobName, favoritesJobPath); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening job-scoped My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying job-scoped My Runs shows mobile-app only",
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(triggerJobDisplay, mobileNum, "Success")),
		driver.Absent(webappJobName),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-from-job"); err != nil {
		return err
	}
	// Reset to show both runs.
	if err := sess.SendKeys(ctx, "R"); err != nil {
		return fmt.Errorf("resetting My Runs filter: %w", err)
	}
	return mustWait(ctx, sess, "verifying reset shows both jobs",
		driver.PaneRegion("runs"),
		driver.Present(favoritesJobName),
		driver.Present(webappJobName),
	)
}

func verifyMyRunsFilterAndSort(ctx context.Context, sess DriverSession, mobileNum, webappNum int64) error {
	// Name filter via /.
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("opening My Runs filter editor: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for filter editor",
		driver.PaneRegion("filter"),
		driver.Present("Name:"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, webappJobName); err != nil {
		return fmt.Errorf("typing name filter: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("applying name filter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying name filter isolates webapp-build",
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(webappJobDisplay, webappNum, "Success")),
		driver.Absent(favoritesJobName),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-filtered-name"); err != nil {
		return err
	}

	// Reset filter via R.
	if err := sess.SendKeys(ctx, "R"); err != nil {
		return fmt.Errorf("resetting name filter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying both rows back after reset",
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(triggerJobDisplay, mobileNum, "Success")),
		driver.PresentRegex(myRunsJobRowPattern(webappJobDisplay, webappNum, "Success")),
	); err != nil {
		return err
	}

	// Status filter via t -> select Failure (no matching rows).
	if err := sess.SendKeys(ctx, "t"); err != nil {
		return fmt.Errorf("opening status filter: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for status filter options",
		driver.PaneRegion("filter"),
		driver.Present("Status:"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "j", "Enter"); err != nil {
		return fmt.Errorf("selecting non-matching status filter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Failed status filter summary",
		driver.PaneRegion("my runs"),
		driver.Present("Status: Failed"),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying status filter empty state",
		driver.PaneRegion("runs"),
		driver.Present("No runs match the current filter"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "R"); err != nil {
		return fmt.Errorf("resetting status filter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying both rows restored",
		driver.PaneRegion("runs"),
		driver.Present(favoritesJobName),
		driver.Present(webappJobName),
	); err != nil {
		return err
	}

	// Sort cycling (s) and direction toggling (S).
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling sort to Duration: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Duration descending sort",
		driver.PaneRegion("my runs"),
		driver.PresentRegex(orderDurDescRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-sort-duration-desc"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "S"); err != nil {
		return fmt.Errorf("toggling sort direction ascending: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Duration ascending sort",
		driver.PaneRegion("my runs"),
		driver.PresentRegex(orderDurAscRe),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling sort to Status: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Status ascending sort",
		driver.PaneRegion("my runs"),
		driver.PresentRegex(orderStatusAscRe),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "R"); err != nil {
		return fmt.Errorf("resetting sort order: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying sort summary cleared after reset",
		driver.PaneRegion("my runs"),
		driver.Absent("Order: Status"),
		driver.Absent("Order: Duration"),
	); err != nil {
		return err
	}
	return mustWait(ctx, sess, "verifying Date descending default after reset",
		driver.PaneRegion("runs"),
		driver.Present(favoritesJobName),
		driver.Present(webappJobName),
	)
}

func verifyMyRunsNavigation(ctx context.Context, sess DriverSession, webappNum int64) error {
	// Ensure we're on the first row (webapp-build, most recently triggered).
	if err := sess.SendKeys(ctx, "g"); err != nil {
		return fmt.Errorf("jumping to top row in My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying webapp-build selected",
		driver.PaneRegion("runs"),
		driver.SelectedRegex(myRunsJobRowPattern(webappJobDisplay, webappNum, "Success")),
	); err != nil {
		return err
	}
	// Enter opens the selected build.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build from My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for build page header",
		driver.ScreenRegion(),
		driver.Present(fmt.Sprintf("Build #%d", webappNum)),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-nav-build"); err != nil {
		return err
	}
	// Back to My Runs, then Ctrl+J opens the owning job.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning to My Runs from build: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying back on My Runs",
		driver.FooterRegion(),
		driver.PresentRegex(localMyRuns),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-j"); err != nil {
		return fmt.Errorf("opening job from My Runs with Ctrl+J: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, webappJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for webapp-build job breadcrumb: %w", err)
	}
	if err := snap(ctx, sess, "my-runs-nav-job"); err != nil {
		return err
	}
	// Return to unfiltered My Runs via m -> R.
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("reopening My Runs from job: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for My Runs",
		driver.FooterRegion(),
		driver.PresentRegex(localMyRuns),
	); err != nil {
		return err
	}
	return sess.SendKeys(ctx, "R")
}

func verifyMyRunsDeleteAndReload(ctx context.Context, sc *ScenarioContext, sess DriverSession, mobileNum, webappNum int64) error {
	if err := mustWait(ctx, sess, "verifying both rows present before delete",
		driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(webappJobDisplay, webappNum, "Success")),
		driver.PresentRegex(myRunsJobRowPattern(triggerJobDisplay, mobileNum, "Success")),
	); err != nil {
		return err
	}
	// Move to webapp-build row and delete it immediately with d.
	if err := sess.SendKeys(ctx, "g"); err != nil {
		return fmt.Errorf("selecting top row before delete: %w", err)
	}
	if err := sess.SendKeys(ctx, "d"); err != nil {
		return fmt.Errorf("deleting top My Runs row: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying only 1 run remains in UI",
		driver.PaneRegion("runs"),
		driver.Absent(webappJobName),
		driver.PresentRegex(myRunsJobRowPattern(triggerJobDisplay, mobileNum, "Success")),
	); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 1); err != nil {
		return err
	}
	if err := snap(ctx, sess, "my-runs-after-delete"); err != nil {
		return err
	}
	// Restart and verify deletion persisted in SQLite and UI.
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected state %q after restart, got %q", "home", restarted.State)
	}
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs after restart: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying deleted row stayed gone after reload",
		driver.PaneRegion("runs"),
		driver.Absent(webappJobName),
		driver.PresentRegex(myRunsJobRowPattern(triggerJobDisplay, mobileNum, "Success")),
	); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 1); err != nil {
		return err
	}
	out, err := sess.QueryDB(ctx, `SELECT build_id FROM runs`)
	if err != nil {
		return err
	}
	rows, err := parseTableRows(out)
	if err != nil {
		return err
	}
	wantBuild := strconv.FormatInt(mobileNum, 10)
	if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0] != wantBuild {
		return fmt.Errorf("expected only build %s retained after delete+reload, got %v", wantBuild, rows)
	}
	return snap(ctx, sess, "my-runs-after-reload")
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	navJobName      = "mobile-app"
	navJobPath      = "DevTeam/Frontend/mobile-app"
	navJobParent    = "DevTeam » Frontend"
	navJobURLPath   = "/job/DevTeam/job/Frontend/job/mobile-app"
	navSearchTitle  = "Global Search"
	navBuildsTitle  = `\[1\] builds`
	navStagesTitle  = `\[1\] stages`
	navStepsTitle   = `\[2\] steps`
	navLogTitle     = `\[3\] log`
	navKnownLogText = "Running unit tests..."
)

var (
	navJobCrumbRe    = navCrumbRegex("")
	navBuildHeaderRe = regexp.MustCompile(`Build #[0-9]+\b`)
	navBuildsRe      = regexp.MustCompile(navBuildsTitle)
	navStagesRe      = regexp.MustCompile(navStagesTitle)
	navStepsRe       = regexp.MustCompile(navStepsTitle)
	navLogRe         = regexp.MustCompile(navLogTitle)
	navLoadingRe     = regexp.MustCompile(`Loading (?:job|build|stages|\S+ stage)\.\.\.|Loading .* stage…`)
	navLogPendingRe  = regexp.MustCompile(`[\x{2801}-\x{28FF}]|^[ \t]*(?:Loading|Fetching)(?:[ \t].*)?(?:\.{3}|…)`)
	navLogMatchRe    = regexp.MustCompile(`Matches: [1-9][0-9]*/[1-9][0-9]*`)
	navHomeCrumbRe   = regexp.MustCompile(`(?i)Local.*home`)
)

type fixtureBuildInfo struct {
	Number int    `json:"number"`
	Result string `json:"result"`
}

type fixtureStage struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type fixtureRunDescribe struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Status string         `json:"status"`
	Stages []fixtureStage `json:"stages"`
}

// runSearchJobBuildLog exercises Global Search -> job -> build -> log -> back
// navigation against the exact seeded DevTeam/Frontend/mobile-app pipeline
// without fixed build numbers, fixed sleeps, persistent mutations, or extra builds.
func runSearchJobBuildLog(ctx context.Context, sc *ScenarioContext) error {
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

	sess := sc.Session()
	if err := snap(ctx, sess, "nav-01-home"); err != nil {
		return err
	}

	buildInfo, err := fetchFixtureBuild(ctx, sess, navJobURLPath)
	if err != nil {
		return err
	}

	if err := sess.Note(fmt.Sprintf("Jenkins fixture %s lastCompletedBuild #%d (%s)", navJobPath, buildInfo.Number, buildInfo.Result)); err != nil {
		return err
	}
	if err := openExactJobViaGlobalSearch(ctx, sess, navJobName, navJobParent, navJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-03-job-page"); err != nil {
		return err
	}

	stages, err := fetchFixtureStages(ctx, sess, navJobURLPath, buildInfo.Number)
	if err != nil {
		return err
	}
	if err := openBuildAndVerifyStages(ctx, sess, buildInfo.Number, stages); err != nil {
		return err
	}

	knownLogLine, err := fetchFixtureLogLine(ctx, sess, navJobURLPath, buildInfo.Number, navKnownLogText)
	if err != nil {
		return err
	}
	if err := openLogAndVerifyLine(ctx, sess, buildInfo.Number, knownLogLine); err != nil {
		return err
	}

	return navigateBackAndVerifyDestinations(ctx, sess, sc.Env.JenkinsURL, buildInfo.Number)
}

// fetchFixtureLogLine verifies that wantMarker appears in Jenkins' read-only
// consoleText for the exact correlated build and returns that marker string.
func fetchFixtureLogLine(ctx context.Context, sess DriverSession, jobURLPath string, buildNum int, wantMarker string) (string, error) {
	apiPath := fmt.Sprintf("%s/%d/consoleText", strings.TrimRight(jobURLPath, "/"), buildNum)
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return "", fmt.Errorf("fetching console log from %s: %w", apiPath, err)
	}
	if !regexp.MustCompile(`(?m)` + regexp.QuoteMeta(wantMarker) + `[\t \r]*$`).Match(raw) {
		return "", fmt.Errorf("Jenkins console log %s missing expected line %q", apiPath, wantMarker)
	}
	if err := sess.Note(fmt.Sprintf("Jenkins GET %s contains line %q", apiPath, wantMarker)); err != nil {
		return "", err
	}
	return wantMarker, nil
}

// openLogAndVerifyLine opens and zooms the full console log, searches for
// the Jenkins-verified line, and waits for the cursor to land on that line
// inside the loaded [3] log pane.
func openLogAndVerifyLine(
	ctx context.Context,
	sess DriverSession,
	buildNum int,
	knownLine string,
) error {
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("focusing full console log for build #%d: %w", buildNum, err)
	}
	logCrumbRe := navCrumbRegex(fmt.Sprintf("  %d  console", buildNum))
	if _, err := sess.WaitCrumb(ctx, logCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for console log breadcrumb for build #%d: %w", buildNum, err)
	}
	loaded := logLoadedCheck(buildNum)
	if err := waitNavCheck(ctx, sess, fmt.Sprintf("waiting for full console log to load for build #%d", buildNum), loaded); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("zooming the full console: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for zoomed log border indicator",
		driver.ScreenRegion(),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}

	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("focusing log search input: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for log search input", loaded.Region, driver.Present("Search in logs...")); err != nil {
		return err
	}
	if err := sess.Type(ctx, knownLine); err != nil {
		return fmt.Errorf("typing known log line %q in log search: %w", knownLine, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting log search for %q: %w", knownLine, err)
	}
	if err := waitNavCheck(ctx, sess, fmt.Sprintf("waiting for log cursor on Jenkins line %q", knownLine), logCursorCheck(buildNum, knownLine)); err != nil {
		return err
	}
	return snap(ctx, sess, "nav-06-log-viewer")
}

func logLoadedCheck(buildNum int) driver.CheckSpec {
	return driver.CheckSpec{
		Region: driver.PaneRegionRegex(navLogRe),
		Clauses: []driver.Clause{
			driver.BorderNoteRegex(regexp.MustCompile(fmt.Sprintf(`^Full Console \(#%d\)(?:$| · )`, buildNum))),
			driver.Present("Loaded:"),
			// The viewer also spins while applying search results. Require it to
			// settle even when a match counter and loaded range already render.
			driver.AbsentRegex(navLogPendingRe),
		},
	}
}

func logCursorCheck(buildNum int, knownLine string) driver.CheckSpec {
	check := logLoadedCheck(buildNum)
	// The viewer draws › after the line-number separator only on the cursor row.
	cursorLine := regexp.MustCompile(`^\s*[1-9][0-9]*\s*│›\s*` + regexp.QuoteMeta(knownLine) + `\s*$`)
	check.Clauses = append(check.Clauses, driver.PresentRegex(navLogMatchRe), driver.PresentRegex(cursorLine))
	return check
}

// navigateBackAndVerifyDestinations unwinds from zoomed log -> split build ->
// job -> home, asserting the active destination breadcrumb and rejecting stale
// foreground/background artifacts at every step.
func navigateBackAndVerifyDestinations(
	ctx context.Context,
	sess DriverSession,
	serverURL string,
	buildNum int,
) error {
	// 1. Unzoom log back to split build page.
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("unzooming console log back to build #%d: %w", buildNum, err)
	}
	if err := mustWait(ctx, sess, "waiting for split build layout after unzoom", driver.ScreenRegion(),
		driver.Present("[1] stages"), driver.Absent("zoomed")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "1"); err != nil {
		return fmt.Errorf("returning focus to build stages: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, navCrumbRegex(fmt.Sprintf("  %d", buildNum)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for build #%d breadcrumb after focusing stages: %w", buildNum, err)
	}
	if err := waitBuildLoaded(ctx, sess, buildNum); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-07-back-build"); err != nil {
		return err
	}

	// 2. Back to the same job in router history.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning from build #%d to %s job page: %w", buildNum, navJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after returning from build: %w", navJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, buildNum); err != nil {
		return fmt.Errorf("after returning to job page: %w", err)
	}
	if err := waitNavCheck(ctx, sess, "checking for stale build content on job page", backJobScreenCheck()); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-08-back-job"); err != nil {
		return err
	}

	// 3. Navigate back to Home via `b`.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back from %s to home: %w", navJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, navHomeCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for home breadcrumb after back navigation: %w", err)
	}
	serverRe := regexp.MustCompile(`Server\s+` + regexp.QuoteMeta(serverURL))
	if err := mustWait(ctx, sess, "verifying home destination active after back navigation",
		driver.ScreenRegion(),
		driver.PresentRegex(serverRe),
		driver.Absent("Health Score:"),
		driver.Absent(fmt.Sprintf("Build #%d", buildNum)),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "nav-09-back-home")
}

func waitNavCheck(ctx context.Context, sess DriverSession, what string, spec driver.CheckSpec) error {
	return mustWait(ctx, sess, what, spec.Region, spec.Clauses...)
}

func jobSelectionCheck(buildNum int) driver.CheckSpec {
	return driver.CheckSpec{
		Region:  driver.PaneRegionRegex(navBuildsRe),
		Clauses: []driver.Clause{driver.SelectedRegex(buildTokenRegex(buildNum))},
	}
}

func buildLoadedCheck(buildNum int) driver.CheckSpec {
	return driver.CheckSpec{
		Region: driver.ScreenRegion(),
		Clauses: []driver.Clause{
			driver.PresentRegex(regexp.MustCompile(fmt.Sprintf(`Build #%d\b`, buildNum))),
			driver.Present("Stage ID:"),
			driver.AbsentRegex(navLoadingRe),
		},
	}
}

// The timeline highlights only the stage label, not a full row. Match its
// selection caret together with the stage name inside the stages pane. The
// name column may be followed by the 0s grid line (│), a timeline bar starting
// at column 0 (▄, ─, ╌, ┄, or running pulse blocks ▂▃▅), a duration, or EOL.
func selectedStage(stageName string) driver.Clause {
	return driver.PresentRegex(selectedStageRegex(stageName, false))
}

func selectedStageRegex(stageName string, allowTreePrefix bool) *regexp.Regexp {
	prefix := ""
	if allowTreePrefix {
		prefix = `(?:[├└]─\s+)?`
	}
	return regexp.MustCompile(`^\s*▸\s+` + prefix + `(?:\S+\s+)?` + regexp.QuoteMeta(stageName) + `\s*(?:[│▂▃▄▅─╌┄]|\d+(?:ms|[hms])\b|$)`)
}

func backJobScreenCheck() driver.CheckSpec {
	return driver.CheckSpec{
		Region:  driver.ScreenRegion(),
		Clauses: []driver.Clause{driver.AbsentRegex(navBuildHeaderRe), driver.AbsentRegex(navLoadingRe)},
	}
}

// fetchFixtureStages reads the wfapi stage list for a specific build number
// from Jenkins' read-only API.
func fetchFixtureStages(ctx context.Context, sess DriverSession, jobURLPath string, buildNum int) ([]fixtureStage, error) {
	apiPath := fmt.Sprintf("%s/%d/wfapi/describe", strings.TrimRight(jobURLPath, "/"), buildNum)
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return nil, fmt.Errorf("fetching fixture stages from %s: %w", apiPath, err)
	}
	var desc fixtureRunDescribe
	if err := json.Unmarshal(raw, &desc); err != nil {
		return nil, fmt.Errorf("parsing fixture stages from %s: %w", apiPath, err)
	}
	if len(desc.Stages) < 2 {
		return nil, fmt.Errorf("fixture %s #%d has %d stage(s), need at least 2 to verify stage selection movement", jobURLPath, buildNum, len(desc.Stages))
	}
	return desc.Stages, nil
}

// openBuildAndVerifyStages opens the currently selected build from [1] builds,
// waits for loaded build details (rejecting loading/spinner placeholders),
// verifies all fixture stage names inside [1] stages, checks the initial
// selected stage in [1] stages, then moves down one stage and verifies both
// [1] stages selection and [2] steps context update.
func openBuildAndVerifyStages(
	ctx context.Context,
	sess DriverSession,
	buildNum int,
	stages []fixtureStage,
) error {
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d from [1] builds: %w", buildNum, err)
	}
	if _, err := sess.WaitCrumb(ctx, navCrumbRegex(fmt.Sprintf("  %d", buildNum)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for build #%d breadcrumb: %w", buildNum, err)
	}
	if err := waitBuildLoaded(ctx, sess, buildNum); err != nil {
		return err
	}

	stagesPane := driver.PaneRegionRegex(navStagesRe)
	clauses := make([]driver.Clause, 0, len(stages)+1)
	for _, st := range stages {
		clauses = append(clauses, driver.Present(st.Name))
	}
	clauses = append(clauses, selectedStage(stages[0].Name))
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying build #%d stages and initial selection %q in [1] stages pane", buildNum, stages[0].Name),
		stagesPane, clauses...); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-04-build-page"); err != nil {
		return err
	}

	// Move selection down in [1] stages and verify [2] steps reflects the new stage.
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving stage selection to %q: %w", stages[1].Name, err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying %q selected in [1] stages pane", stages[1].Name),
		stagesPane, selectedStage(stages[1].Name)); err != nil {
		return err
	}
	stepsPane := driver.PaneRegionRegex(navStepsRe)
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying [2] steps shows Stage: %s", stages[1].Name),
		stepsPane, driver.Present("Stage: "+stages[1].Name)); err != nil {
		return err
	}
	return snap(ctx, sess, "nav-05-build-stage-selected")
}

// waitBuildLoaded waits until the build header matches buildNum, loaded stage
// metadata ("Stage ID:") is visible, and no loading placeholder remains.
func waitBuildLoaded(ctx context.Context, sess DriverSession, buildNum int) error {
	return waitNavCheck(ctx, sess, fmt.Sprintf("waiting for build #%d loaded details", buildNum), buildLoadedCheck(buildNum))
}

// fetchFixtureBuild reads the latest completed build for jobURLPath from Jenkins'
// read-only API so navigation assertions correlate with live fixture state rather
// than a hardcoded build number.
func fetchFixtureBuild(ctx context.Context, sess DriverSession, jobURLPath string) (fixtureBuildInfo, error) {
	apiPath := strings.TrimRight(jobURLPath, "/") + "/api/json?tree=lastCompletedBuild[number,result]"
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return fixtureBuildInfo{}, fmt.Errorf("fetching fixture build info from %s: %w", apiPath, err)
	}
	var payload struct {
		LastCompletedBuild *fixtureBuildInfo `json:"lastCompletedBuild"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fixtureBuildInfo{}, fmt.Errorf("parsing fixture build info from %s: %w", apiPath, err)
	}
	if payload.LastCompletedBuild == nil || payload.LastCompletedBuild.Number <= 0 {
		return fixtureBuildInfo{}, fmt.Errorf("fixture %s has no completed build", jobURLPath)
	}
	return *payload.LastCompletedBuild, nil
}

// openExactJobViaGlobalSearch opens Global Search from the active view, searches
// for jobName, confirms the single result matches parentPath and jobName inside
// the dialog, opens it, and waits for the exact destination breadcrumb and the
// fixture build number selected inside the [1] builds pane.
func openExactJobViaGlobalSearch(
	ctx context.Context,
	sess DriverSession,
	jobName string,
	parentPath string,
	crumbRe *regexp.Regexp,
	wantBuildNum int,
) error {
	searchDialog := driver.DialogRegion(navSearchTitle)
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search dialog", searchDialog,
		driver.Present(navSearchTitle)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search input: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search dialog after clear", searchDialog,
		driver.Present(navSearchTitle)); err != nil {
		return err
	}
	if err := sess.Type(ctx, jobName); err != nil {
		return fmt.Errorf("typing %q in Global Search: %w", jobName, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting Global Search for %q: %w", jobName, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for unambiguous 1 item result for %s: %w", navJobPath, err)
	}
	leafRe := regexp.MustCompile(`\s` + regexp.QuoteMeta(jobName) + `(?:\s|$)`)
	parentRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(parentPath) + `\s*$`)
	if err := mustWait(ctx, sess, "waiting for exact "+navJobPath+" row selection in Global Search", searchDialog,
		driver.SelectedRegex(leafRe), driver.PresentRegex(parentRe)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-02-search-results"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening %s from Global Search: %w", navJobPath, err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search to close: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb: %w", navJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, wantBuildNum); err != nil {
		return err
	}
	return nil
}

// waitJobBuildSelected waits for the [1] builds pane to highlight the exact
// correlated fixture build number (#N).
func waitJobBuildSelected(ctx context.Context, sess DriverSession, wantBuildNum int) error {
	return waitNavCheck(ctx, sess, fmt.Sprintf("waiting for #%d selected in [1] builds pane", wantBuildNum), jobSelectionCheck(wantBuildNum))
}

func navCrumbRegex(suffix string) *regexp.Regexp {
	path := "DevTeam  Frontend  mobile-app" + suffix
	return regexp.MustCompile(`│\s+` + regexp.QuoteMeta(path) + `\s+(?:│\s+)?\? help\s*$`)
}

func buildTokenRegex(buildNum int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`#%d(?:\s|$|│)`, buildNum))
}

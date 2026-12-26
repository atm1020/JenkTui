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
	navJobCrumbRe    = regexp.MustCompile(`DevTeam.*Frontend.*mobile-app`)
	navBuildsRe      = regexp.MustCompile(navBuildsTitle)
	navStagesRe      = regexp.MustCompile(navStagesTitle)
	navStepsRe       = regexp.MustCompile(navStepsTitle)
	navLogRe         = regexp.MustCompile(navLogTitle)
	navLoadingRe     = regexp.MustCompile(`Loading (?:job|build|stages|\S+ stage)\.\.\.|Loading .* stage…`)
	navLogMatchRe    = regexp.MustCompile(`[1-9][0-9]*/[1-9][0-9]*`)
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
	if err := openBuildAndVerifyStages(ctx, sess, navJobName, buildInfo.Number, stages); err != nil {
		return err
	}

	knownLogLine, err := fetchFixtureLogLine(ctx, sess, navJobURLPath, buildInfo.Number, navKnownLogText)
	if err != nil {
		return err
	}
	if err := openLogAndVerifyLine(ctx, sess, navJobName, buildInfo.Number, knownLogLine); err != nil {
		return err
	}

	return navigateBackAndVerifyDestinations(ctx, sess, sc.Env.JenkinsURL, navJobName, buildInfo.Number)
}

// fetchFixtureLogLine verifies that wantMarker appears in Jenkins' read-only
// consoleText for the exact correlated build and returns that marker string.
func fetchFixtureLogLine(ctx context.Context, sess DriverSession, jobURLPath string, buildNum int, wantMarker string) (string, error) {
	apiPath := fmt.Sprintf("%s/%d/consoleText", strings.TrimRight(jobURLPath, "/"), buildNum)
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return "", fmt.Errorf("fetching console log from %s: %w", apiPath, err)
	}
	logText := string(raw)
	if !strings.Contains(logText, wantMarker) {
		return "", fmt.Errorf("Jenkins console log %s missing expected line %q", apiPath, wantMarker)
	}
	return wantMarker, nil
}

// openLogAndVerifyLine opens the zoomed full console log (`L`), searches for
// the Jenkins-verified line, and asserts it is rendered inside the [3] log pane
// with a non-zero match counter and loaded status line.
func openLogAndVerifyLine(
	ctx context.Context,
	sess DriverSession,
	jobName string,
	buildNum int,
	knownLine string,
) error {
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("opening zoomed console log for build #%d: %w", buildNum, err)
	}
	logCrumbRe := regexp.MustCompile(regexp.QuoteMeta(jobName) + `.*console`)
	if _, err := sess.WaitCrumb(ctx, logCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for console log breadcrumb for build #%d: %w", buildNum, err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for zoomed console log to load for build #%d", buildNum),
		logPane,
		driver.Present("Loaded:"),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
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
	if err := sess.Type(ctx, knownLine); err != nil {
		return fmt.Errorf("typing known log line %q in log search: %w", knownLine, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting log search for %q: %w", knownLine, err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying Jenkins log line %q inside [3] log pane", knownLine),
		logPane,
		driver.Present(knownLine),
		driver.PresentRegex(navLogMatchRe),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "nav-06-log-viewer")
}

// navigateBackAndVerifyDestinations unwinds from zoomed log -> split build ->
// job -> home, asserting the active destination breadcrumb and rejecting stale
// foreground/background artifacts at every step.
func navigateBackAndVerifyDestinations(
	ctx context.Context,
	sess DriverSession,
	serverURL string,
	jobName string,
	buildNum int,
) error {
	// 1. Unzoom log back to split build page.
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("unzooming console log back to build #%d: %w", buildNum, err)
	}
	buildCrumbRe := regexp.MustCompile(regexp.QuoteMeta(jobName) + `.*\b` + fmt.Sprintf("%d", buildNum) + `\b`)
	if _, err := sess.WaitCrumb(ctx, buildCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for build #%d breadcrumb after unzoom: %w", buildNum, err)
	}
	if err := mustWait(ctx, sess, "verifying console breadcrumb cleared after unzoom",
		driver.FooterRegion(), driver.Absent("console")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying split build #%d active after unzoom", buildNum),
		driver.ScreenRegion(),
		driver.Present(fmt.Sprintf("Build #%d", buildNum)),
		driver.Present("Stage ID:"),
		driver.Absent("zoomed"),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-07-back-build"); err != nil {
		return err
	}

	// 2. Return from build page to job page via Ctrl+J.
	if err := sess.SendKeys(ctx, "C-j"); err != nil {
		return fmt.Errorf("returning from build #%d to %s job page: %w", buildNum, navJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after returning from build: %w", navJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, buildNum); err != nil {
		return fmt.Errorf("after returning to job page: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying Build #%d is no longer active on job page", buildNum),
		driver.ScreenRegion(),
		driver.Absent(fmt.Sprintf("Build #%d", buildNum)),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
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

// Immediate assertion helpers used by offline negative tests to prove that
// wrong build numbers, loading spinners, wrong panes, and stale backgrounds fail.

func assertJobBuildSelectedNow(ctx context.Context, sess DriverSession, wantBuildNum int) error {
	_, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  driver.PaneRegionRegex(navBuildsRe),
		Clauses: []driver.Clause{driver.SelectedRegex(buildTokenRegex(wantBuildNum))},
	})
	return err
}

func assertBuildLoadedNow(ctx context.Context, sess DriverSession, buildNum int) error {
	_, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region: driver.ScreenRegion(),
		Clauses: []driver.Clause{
			driver.Present(fmt.Sprintf("Build #%d", buildNum)),
			driver.Present("Stage ID:"),
			driver.AbsentRegex(navLoadingRe),
		},
	})
	return err
}

func assertStageInPaneNow(ctx context.Context, sess DriverSession, stageName string) error {
	_, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  driver.PaneRegionRegex(navStagesRe),
		Clauses: []driver.Clause{driver.Selected(stageName)},
	})
	return err
}

func assertJobDestinationActiveNow(ctx context.Context, sess DriverSession, buildNum int) error {
	if _, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  driver.FooterRegion(),
		Clauses: []driver.Clause{driver.PresentRegex(navJobCrumbRe), driver.Absent("console")},
	}); err != nil {
		return err
	}
	if _, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  driver.ScreenRegion(),
		Clauses: []driver.Clause{driver.Absent(fmt.Sprintf("Build #%d", buildNum))},
	}); err != nil {
		return err
	}
	return assertJobBuildSelectedNow(ctx, sess, buildNum)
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
	jobName string,
	buildNum int,
	stages []fixtureStage,
) error {
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d from [1] builds: %w", buildNum, err)
	}
	buildCrumbRe := regexp.MustCompile(regexp.QuoteMeta(jobName) + `.*\b` + fmt.Sprintf("%d", buildNum) + `\b`)
	if _, err := sess.WaitCrumb(ctx, buildCrumbRe, driver.DefaultWaitTimeout); err != nil {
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
	clauses = append(clauses, driver.Selected(stages[0].Name))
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
		stagesPane, driver.Selected(stages[1].Name)); err != nil {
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
	return mustWait(ctx, sess, fmt.Sprintf("waiting for build #%d loaded details", buildNum),
		driver.ScreenRegion(),
		driver.Present(fmt.Sprintf("Build #%d", buildNum)),
		driver.Present("Stage ID:"),
		driver.AbsentRegex(navLoadingRe),
	)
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
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for unambiguous 1 item result for %s: %w", navJobPath, err)
	}
	if err := mustWait(ctx, sess, "waiting for exact "+navJobPath+" result in Global Search", searchDialog,
		driver.Present(jobName),
		driver.Present(parentPath),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "nav-02-search-results"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing Global Search results: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for "+navJobPath+" row selection in Global Search", searchDialog,
		driver.Selected(jobName)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening %s from Global Search: %w", navJobPath, err)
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
	buildRe := buildTokenRegex(wantBuildNum)
	buildsPane := driver.PaneRegionRegex(navBuildsRe)
	return mustWait(ctx, sess, fmt.Sprintf("waiting for #%d selected in [1] builds pane", wantBuildNum), buildsPane,
		driver.SelectedRegex(buildRe))
}

func buildTokenRegex(buildNum int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`#%d(?:\s|$|│)`, buildNum))
}

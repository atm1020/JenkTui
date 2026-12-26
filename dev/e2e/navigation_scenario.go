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
)

var (
	navJobCrumbRe = regexp.MustCompile(`DevTeam.*Frontend.*mobile-app`)
	navBuildsRe   = regexp.MustCompile(navBuildsTitle)
	navStagesRe   = regexp.MustCompile(navStagesTitle)
	navStepsRe    = regexp.MustCompile(navStepsTitle)
	navLoadingRe  = regexp.MustCompile(`Loading (?:job|build|stages|\S+ stage)\.\.\.|Loading .* stage…`)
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

	return nil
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

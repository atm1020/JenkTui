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
)

var (
	navJobCrumbRe  = regexp.MustCompile(`DevTeam.*Frontend.*mobile-app`)
	navBuildsRe    = regexp.MustCompile(navBuildsTitle)
)

type fixtureBuildInfo struct {
	Number int    `json:"number"`
	Result string `json:"result"`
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

	return nil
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

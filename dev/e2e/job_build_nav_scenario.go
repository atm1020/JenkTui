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
	scenarioJobBuildMasterDetail = "job-build-master-detail"
	webappJobName                = "webapp-build"
	webappJobPath                = "DevTeam/Frontend/webapp-build"
	webappJobParent              = "DevTeam » Frontend"
	webappJobURLPath             = "/job/DevTeam/job/Frontend/job/webapp-build"
	jobStagesPaneTitle           = `\[2\] stages`
)

var (
	webappJobCrumbRe   = webappCrumbRegex("")
	jobStagesPaneRe    = regexp.MustCompile(jobStagesPaneTitle)
	jobHealthSummaryRe = regexp.MustCompile(`Health Score:\s*[0-9]+%|No health report available`)
	zoomedStagesRe     = regexp.MustCompile(`\[1\] stages.*zoomed`)
	buildParamsTitle   = "Build Parameters"
)

type fixtureBuildList struct {
	Builds []fixtureBuildInfo `json:"builds"`
}

func registerJobBuildNavScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioJobBuildMasterDetail,
		Routes: []string{
			"job-and-build/job-stage-preview",
			"job-and-build/job-filter-builds",
			"job-and-build/build-from-job-stage",
			"job-and-build/build-zoom-stages",
			"job-and-build/build-params",
			"job-and-build/job-from-build",
			"search-and-browse/forward",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Job identity, summary, multi-build selection/movement and inline filter on webapp-build, stage preview drill-in, build zoom stages, build params, Ctrl+J return, and Back/Forward",
		Run:         runJobBuildMasterDetail,
	})
}

func runJobBuildMasterDetail(ctx context.Context, sc *ScenarioContext) error {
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
	builds, err := fetchFixtureCompletedBuilds(ctx, sess, webappJobURLPath, 2)
	if err != nil {
		return err
	}
	newest := builds[0].Number
	older := builds[1].Number
	if err := sess.Note(fmt.Sprintf("Jenkins fixture %s completed builds: newest=#%d older=#%d", webappJobPath, newest, older)); err != nil {
		return err
	}

	if err := openJobViaGlobalSearch(ctx, sess, webappJobName, webappJobPath, webappJobParent, webappJobCrumbRe, newest); err != nil {
		return err
	}

	// Verify job identity and summary bar.
	if err := mustWait(ctx, sess, "verifying webapp-build identity and health summary",
		driver.ScreenRegion(),
		driver.Present("DevTeam  Frontend  webapp-build"),
		driver.PresentRegex(jobHealthSummaryRe),
		driver.Present("[1] builds"),
		driver.Present("[2] stages"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-01-webapp-job"); err != nil {
		return err
	}

	// Move build selection down and verify [2] stages updates live to the older build.
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving selection from #%d to #%d: %w", newest, older, err)
	}
	if err := waitJobBuildSelected(ctx, sess, older); err != nil {
		return fmt.Errorf("expected older build #%d selected after j: %w", older, err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying [2] stages previews #%d", older),
		driver.ScreenRegion(),
		driver.PresentRegex(regexp.MustCompile(fmt.Sprintf(`\[2\] stages.*#%d`, older))),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-02-build-moved"); err != nil {
		return err
	}

	// Filter builds inline with `/` to isolate the older build, commit, then clear with Esc.
	if err := verifyBuildInlineFilter(ctx, sess, newest, older); err != nil {
		return err
	}

	// Return selection to the newest build before previewing stages.
	if err := sess.SendKeys(ctx, "g"); err != nil {
		return fmt.Errorf("jumping back to newest build #%d: %w", newest, err)
	}
	if err := waitJobBuildSelected(ctx, sess, newest); err != nil {
		return fmt.Errorf("expected newest build #%d selected after g: %w", newest, err)
	}

	// Switch focus to [2] stages, move past Install -> Unit (skipping Parallel Tests wrapper), and drill straight into that stage.
	if err := sess.SendKeys(ctx, "2"); err != nil {
		return fmt.Errorf("focusing [2] stages pane: %w", err)
	}
	jobStagesPane := driver.PaneRegionRegex(jobStagesPaneRe)
	if err := mustWait(ctx, sess, "verifying Install selected in job [2] stages preview",
		jobStagesPane, selectedStage("Install")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving focused stage in [2] stages to Unit: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Unit selected in job [2] stages preview",
		jobStagesPane, selectedTimelineStage("Unit")); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-03-job-stage-focused"); err != nil {
		return err
	}

	// Enter from [2] stages opens the Build page focused directly on Unit.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d focused on Unit stage: %w", newest, err)
	}
	buildCrumbRe := webappCrumbRegex(fmt.Sprintf("  %d", newest))
	if _, err := sess.WaitCrumb(ctx, buildCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for webapp-build #%d breadcrumb: %w", newest, err)
	}
	if err := waitBuildLoaded(ctx, sess, newest); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying build opened focused on Unit stage",
		driver.PaneRegionRegex(navStagesRe), selectedTimelineStage("Unit")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying [2] steps reflects Stage: Unit",
		driver.PaneRegionRegex(navStepsRe), driver.Present("Stage: Unit")); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-04-build-from-stage"); err != nil {
		return err
	}

	// Verify Build Parameters overlay (`p`) opens and closes cleanly on a non-log pane.
	if err := verifyBuildParamsOverlay(ctx, sess); err != nil {
		return err
	}

	// Verify zooming [1] stages (`z`), moving stage, and Enter unzooms + focuses [3] log.
	if err := verifyBuildZoomStages(ctx, sess, newest); err != nil {
		return err
	}

	// Return to the owning job with Ctrl+J.
	if err := sess.SendKeys(ctx, "C-j"); err != nil {
		return fmt.Errorf("returning to %s via Ctrl+J: %w", webappJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, webappJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after Ctrl+J: %w", webappJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, newest); err != nil {
		return fmt.Errorf("expected build #%d selected after Ctrl+J: %w", newest, err)
	}
	if err := snap(ctx, sess, "jb-06-return-ctrl-j"); err != nil {
		return err
	}

	// Verify Back (`b`) returns to the previous build entry (Ctrl+J pushed job) and Forward (`]`) reopens the job.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back from %s to build #%d: %w", webappJobPath, newest, err)
	}
	buildBackCrumbRe := webappCrumbRegex(fmt.Sprintf("  %d  console", newest))
	if _, err := sess.WaitCrumb(ctx, buildBackCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for build #%d breadcrumb after back: %w", newest, err)
	}
	if err := waitBuildLoaded(ctx, sess, newest); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "]"); err != nil {
		return fmt.Errorf("navigating forward back to %s: %w", webappJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, webappJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after forward: %w", webappJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, newest); err != nil {
		return fmt.Errorf("expected build #%d selected after forward: %w", newest, err)
	}
	return snap(ctx, sess, "jb-07-forward-job")
}

func verifyBuildInlineFilter(ctx context.Context, sess DriverSession, newest, older int) error {
	target, excluded := pickNonCollidingFilterTarget(newest, older)
	buildsPane := driver.PaneRegionRegex(navBuildsRe)
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("opening [1] builds inline filter: %w", err)
	}
	if err := sess.Type(ctx, fmt.Sprintf("%d", target)); err != nil {
		return fmt.Errorf("typing build filter %d: %w", target, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("committing build filter: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying build filter isolates #%d", target),
		buildsPane,
		driver.SelectedRegex(buildTokenRegex(target)),
		driver.AbsentRegex(buildTokenRegex(excluded)),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-02b-build-filtered"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("clearing build filter: %w", err)
	}
	return mustWait(ctx, sess, "verifying both builds visible after clearing filter",
		buildsPane,
		driver.PresentRegex(buildTokenRegex(newest)),
		driver.PresentRegex(buildTokenRegex(older)),
	)
}

func pickNonCollidingFilterTarget(newest, older int) (target, excluded int) {
	if isSubsequence(fmt.Sprintf("%d", older), fmt.Sprintf("%d", newest)) {
		return newest, older
	}
	return older, newest
}

func isSubsequence(needle, haystack string) bool {
	ni := 0
	for hi := 0; hi < len(haystack) && ni < len(needle); hi++ {
		if haystack[hi] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func verifyBuildParamsOverlay(ctx context.Context, sess DriverSession) error {
	paramsDialog := driver.DialogRegion(buildParamsTitle)
	if err := sess.SendKeys(ctx, "p"); err != nil {
		return fmt.Errorf("opening Build Parameters overlay: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying empty Build Parameters overlay",
		paramsDialog,
		driver.Present("No parameters used for this build"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "jb-05-build-params"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing Build Parameters overlay: %w", err)
	}
	return sess.WaitRegionGone(ctx, paramsDialog, driver.DefaultWaitTimeout)
}

func verifyBuildZoomStages(ctx context.Context, sess DriverSession, buildNum int) error {
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("zooming [1] stages: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for zoomed stages border",
		driver.ScreenRegion(),
		driver.PresentRegex(zoomedStagesRe),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("pressing Enter on zoomed stages to unzoom and focus [3] log: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying split build restored with [3] log after zoomed stages Enter",
		driver.ScreenRegion(),
		driver.Present(fmt.Sprintf("Build #%d", buildNum)),
		driver.Present("[1] stages"),
		driver.Present("[3] log"),
		driver.AbsentRegex(zoomedStagesRe),
	); err != nil {
		return err
	}
	logFocusCrumbRe := webappCrumbRegex(fmt.Sprintf("  %d  console", buildNum))
	if _, err := sess.WaitCrumb(ctx, logFocusCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("expected [3] log focus console crumb after zoomed stages Enter: %w", err)
	}
	// Confirm [3] log owns keyboard focus via pane-sensitive help (`zoom log`).
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("opening [3] log help to verify focus: %w", err)
	}
	if _, err := sess.Wait(ctx, helpZoomLogRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("[3] log did not receive focus after zoomed stages Enter (help missing 'zoom log'): %w", err)
	}
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("closing [3] log help: %w", err)
	}
	return mustWait(ctx, sess, "verifying [3] log help closed",
		driver.ScreenRegion(),
		driver.AbsentRegex(helpZoomLogRe),
	)
}

func fetchFixtureCompletedBuilds(ctx context.Context, sess DriverSession, jobURLPath string, wantMin int) ([]fixtureBuildInfo, error) {
	apiPath := strings.TrimRight(jobURLPath, "/") + "/api/json?tree=builds[number,result]"
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return nil, fmt.Errorf("fetching fixture build history from %s: %w", apiPath, err)
	}
	var payload fixtureBuildList
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parsing fixture build history from %s: %w", apiPath, err)
	}
	completed := make([]fixtureBuildInfo, 0, len(payload.Builds))
	for _, b := range payload.Builds {
		if b.Number > 0 && b.Result != "" {
			completed = append(completed, b)
		}
	}
	if len(completed) < wantMin {
		return nil, fmt.Errorf("fixture %s has %d completed build(s), need at least %d", jobURLPath, len(completed), wantMin)
	}
	return completed, nil
}

func openJobViaGlobalSearch(
	ctx context.Context,
	sess DriverSession,
	jobName, jobPath, parentPath string,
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
	if err := sess.Type(ctx, jobName); err != nil {
		return fmt.Errorf("typing %q in Global Search: %w", jobName, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting Global Search for %q: %w", jobName, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for unambiguous 1 item result for %s: %w", jobPath, err)
	}
	leafRe := regexp.MustCompile(`\s` + regexp.QuoteMeta(jobName) + `(?:\s|$)`)
	parentRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(parentPath) + `\s*$`)
	if err := mustWait(ctx, sess, "waiting for exact "+jobPath+" row selection in Global Search", searchDialog,
		driver.SelectedRegex(leafRe), driver.PresentRegex(parentRe)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening %s from Global Search: %w", jobPath, err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search to close: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb: %w", jobPath, err)
	}
	if wantBuildNum > 0 {
		return waitJobBuildSelected(ctx, sess, wantBuildNum)
	}
	return nil
}

func selectedTimelineStage(stageName string) driver.Clause {
	return driver.PresentRegex(regexp.MustCompile(`^\s*▸\s+(?:[├└]─\s+)?\S+\s+` + regexp.QuoteMeta(stageName) + `\s*(?:│|$)`))
}

func webappCrumbRegex(suffix string) *regexp.Regexp {
	path := "DevTeam  Frontend  webapp-build" + suffix
	return regexp.MustCompile(`│\s+` + regexp.QuoteMeta(path) + `\s+(?:│\s+)?\? help\s*$`)
}

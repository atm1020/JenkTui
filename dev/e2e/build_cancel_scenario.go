package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioBuildActionsCancel = "build-actions-cancel"

	longScanJobPath    = "Ops/Monitoring/long-running-scan"
	longScanJobName    = "long-running-scan"
	longScanURLPath    = "/job/Ops/job/Monitoring/job/long-running-scan/"
	longScanJobAPI     = longScanURLPath + "api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"
	longScanJobDisplay = "Ops \ueab6 Monitoring \ueab6 long-running-scan"
)

var longScanJobCrumb = regexp.MustCompile(`Ops.*Monitoring.*long-running-scan`)

func registerBuildCancelScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioBuildActionsCancel,
		Routes: []string{
			"build-actions/cancel-from-job",
			"build-actions/cancel-from-build",
			"build-actions/cancel-from-my-runs",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Trigger owned long-running builds, decline cancellation, then confirm cancel from job, build page, and My Runs; verify ABORTED in Jenkins and SQLite",
		Run:         runBuildActionsCancel,
	})
}

func runBuildActionsCancel(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}
	sess := sc.Session()

	baseline, err := observeJobState(ctx, sess, longScanJobAPI, "long-running-scan baseline")
	if err != nil {
		return err
	}
	err = validateIdleCancellableBaseline(baseline, longScanJobPath)
	sc.RecordPrecondition("cancel fixture", "idle buildable long-running-scan with no running builds", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + longScanURLPath

	if err := openJobViaGlobalSearch(ctx, sess, longScanJobName, longScanJobPath, "Ops » Monitoring", longScanJobCrumb, 0); err != nil {
		return err
	}
	if err := snap(ctx, sess, "cancel-before"); err != nil {
		return err
	}

	// 1. Trigger #A, decline cancellation, then confirm from job page.
	buildA, err := triggerCancellableBuild(ctx, sc, sess, jobURL, baseline, 1)
	if err != nil {
		return fmt.Errorf("starting build #A for cancel-from-job: %w", err)
	}
	if err := waitJobBuildSelected(ctx, sess, int(buildA.Number)); err != nil {
		return err
	}
	if err := declineBuildCancel(ctx, sess, buildA.Number); err != nil {
		return err
	}
	stillRunning, err := observeJobState(ctx, sess, longScanJobAPI, "long-running-scan after declined cancel")
	if err != nil {
		return err
	}
	if !isBuildRunning(stillRunning, buildA.Number) {
		return fmt.Errorf("build #%d stopped after declining cancellation: %+v", buildA.Number, stillRunning)
	}
	if err := confirmBuildCancel(ctx, sess, buildA.Number, "cancel-from-job"); err != nil {
		return fmt.Errorf("cancel-from-job: %w", err)
	}
	abortedA, err := waitForAbortedBuild(ctx, sess, buildA.Number)
	if err != nil {
		return fmt.Errorf("waiting for build #A (%d) ABORTED: %w", buildA.Number, err)
	}
	if err := waitCancelPersistence(ctx, sess, jobURL, abortedA, 1); err != nil {
		return fmt.Errorf("verifying build #A persistence: %w", err)
	}

	// 2. Trigger #B and cancel from the build page.
	baseB, err := observeJobState(ctx, sess, longScanJobAPI, "long-running-scan baseline before #B")
	if err != nil {
		return err
	}
	buildB, err := triggerCancellableBuild(ctx, sc, sess, jobURL, baseB, 2)
	if err != nil {
		return fmt.Errorf("starting build #B for cancel-from-build: %w", err)
	}
	if err := waitJobBuildVisibleAndSelect(ctx, sess, buildB.Number); err != nil {
		return err
	}
	if err := openSelectedBuildPage(ctx, sess, buildB.Number); err != nil {
		return err
	}
	if err := confirmBuildCancel(ctx, sess, buildB.Number, "cancel-from-build"); err != nil {
		return fmt.Errorf("cancel-from-build: %w", err)
	}
	abortedB, err := waitForAbortedBuild(ctx, sess, buildB.Number)
	if err != nil {
		return fmt.Errorf("waiting for build #B (%d) ABORTED: %w", buildB.Number, err)
	}
	if err := waitCancelPersistence(ctx, sess, jobURL, abortedB, 2); err != nil {
		return fmt.Errorf("verifying build #B persistence: %w", err)
	}

	// 3. Open My Runs, trigger #C from the long-running-scan row, and cancel from My Runs.
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs for cancel-from-my-runs: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Local My Runs", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs #%d Aborted", abortedB.Number), driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(longScanJobDisplay, abortedB.Number, "Aborted"))); err != nil {
		return err
	}
	baseC, err := observeJobState(ctx, sess, longScanJobAPI, "long-running-scan baseline before #C")
	if err != nil {
		return err
	}
	buildC, err := triggerCancellableBuild(ctx, sc, sess, jobURL, baseC, 3)
	if err != nil {
		return fmt.Errorf("starting build #C for cancel-from-my-runs: %w", err)
	}
	if err := waitAndSelectMyRunsRow(ctx, sess, longScanJobDisplay, buildC.Number); err != nil {
		return err
	}
	if err := confirmBuildCancel(ctx, sess, buildC.Number, "cancel-from-my-runs"); err != nil {
		return fmt.Errorf("cancel-from-my-runs: %w", err)
	}
	abortedC, err := waitForAbortedBuild(ctx, sess, buildC.Number)
	if err != nil {
		return fmt.Errorf("waiting for build #C (%d) ABORTED: %w", buildC.Number, err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs #%d Aborted", abortedC.Number), driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsJobRowPattern(longScanJobDisplay, abortedC.Number, "Aborted"))); err != nil {
		return err
	}
	if err := waitCancelPersistence(ctx, sess, jobURL, abortedC, 3); err != nil {
		return fmt.Errorf("verifying build #C persistence: %w", err)
	}
	return snap(ctx, sess, "cancel-after")
}

func waitCancelPersistence(ctx context.Context, sess DriverSession, jobURL string, build triggerBuild, expectedCount int) error {
	var lastErr error
	err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, 500*time.Millisecond, func(ctx context.Context) (bool, error) {
		lastErr = verifyTriggerPersistenceForJob(ctx, sess, jobURL, longScanJobDisplay, build, expectedCount)
		return lastErr == nil, nil
	})
	if err != nil && lastErr != nil {
		return lastErr
	}
	return err
}

func validateIdleCancellableBaseline(job triggerJob, wantFullName string) error {
	if job.FullName != wantFullName || !job.Buildable || job.InQueue {
		return fmt.Errorf("expected idle buildable %s: %+v", wantFullName, job)
	}
	for _, b := range job.Builds {
		if b.Building || b.Result == "" {
			return fmt.Errorf("fixture %s already has a running build: %+v", wantFullName, b)
		}
	}
	return nil
}

func isBuildRunning(job triggerJob, number int64) bool {
	for _, b := range job.Builds {
		if b.Number == number {
			return b.Building
		}
	}
	return false
}

func triggerCancellableBuild(ctx context.Context, sc *ScenarioContext, sess DriverSession, jobURL string, baseline triggerJob, wantIntents int) (triggerBuild, error) {
	if err := sess.SendKeys(ctx, "C-b"); err != nil {
		return triggerBuild{}, fmt.Errorf("opening trigger dialog: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for trigger confirm dialog", driver.DialogRegion("Confirm"),
		driver.Present("Are you sure you want to trigger a new build for "+longScanJobName+"?")); err != nil {
		return triggerBuild{}, err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return triggerBuild{}, fmt.Errorf("confirming trigger: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return triggerBuild{}, fmt.Errorf("waiting for trigger confirm dialog to close: %w", err)
	}
	toast := regexp.MustCompile(`Build triggered, polling started: .*long-running-scan`)
	if err := mustWait(ctx, sess, "waiting for trigger toast", driver.FooterRegion(), driver.PresentRegex(toast)); err != nil {
		return triggerBuild{}, err
	}
	queueID, err := readLatestTriggerReceipt(ctx, sess, jobURL, wantIntents)
	if err != nil {
		return triggerBuild{}, err
	}
	var started triggerBuild
	err = driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		cur, obsErr := observeJobState(ctx, sess, longScanJobAPI, "waiting for running build")
		if obsErr != nil {
			return false, obsErr
		}
		b, corrErr := correlateTriggerBuild(baseline, cur, queueID)
		if corrErr != nil {
			return false, corrErr
		}
		if b.Number > 0 && b.Building {
			started = b
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return triggerBuild{}, fmt.Errorf("waiting for running build from queue %d: %w", queueID, err)
	}
	// Always stop the build we own if a subsequent assertion fails.
	sc.RegisterBuildCleanup(longScanURLPath, started.Number)
	return started, nil
}

func declineBuildCancel(ctx context.Context, sess DriverSession, buildNumber int64) error {
	if err := sess.SendKeys(ctx, "x"); err != nil {
		return fmt.Errorf("opening cancel dialog for #%d: %w", buildNumber, err)
	}
	question := fmt.Sprintf("Are you sure you want to cancel build #%d?", buildNumber)
	if err := mustWait(ctx, sess, "waiting for cancel confirmation dialog", driver.DialogRegion("Confirm"),
		driver.Present(question)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "cancel-decline-dialog"); err != nil {
		return err
	}
	// Default Enter declines cancellation.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("declining cancel dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for declined cancel dialog to close: %w", err)
	}
	return mustWait(ctx, sess, "waiting for cancellation aborted toast", driver.FooterRegion(),
		driver.Present("Build cancellation aborted"))
}

func confirmBuildCancel(ctx context.Context, sess DriverSession, buildNumber int64, snapName string) error {
	if err := sess.SendKeys(ctx, "x"); err != nil {
		return fmt.Errorf("opening cancel dialog for #%d: %w", buildNumber, err)
	}
	question := fmt.Sprintf("Are you sure you want to cancel build #%d?", buildNumber)
	if err := mustWait(ctx, sess, "waiting for cancel confirmation dialog", driver.DialogRegion("Confirm"),
		driver.Present(question)); err != nil {
		return err
	}
	if err := snap(ctx, sess, snapName); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return fmt.Errorf("confirming cancel for #%d: %w", buildNumber, err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for cancel dialog to close: %w", err)
	}
	return mustWait(ctx, sess, fmt.Sprintf("waiting for #%d cancelled toast", buildNumber), driver.FooterRegion(),
		driver.Present(fmt.Sprintf("Build #%d cancelled successfully", buildNumber)))
}

func waitForAbortedBuild(ctx context.Context, sess DriverSession, buildNumber int64) (triggerBuild, error) {
	var result triggerBuild
	err := driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		cur, obsErr := observeJobState(ctx, sess, longScanJobAPI, fmt.Sprintf("waiting for #%d ABORTED", buildNumber))
		if obsErr != nil {
			return false, obsErr
		}
		for _, b := range cur.Builds {
			if b.Number != buildNumber {
				continue
			}
			result = b
			if b.Building || b.Result == "" {
				continue
			}
			if b.Result != "ABORTED" {
				return false, fmt.Errorf("build #%d finished with %s, want ABORTED", buildNumber, b.Result)
			}
			return true, nil
		}
		return false, nil
	})
	return result, err
}

func waitJobBuildVisibleAndSelect(ctx context.Context, sess DriverSession, buildNumber int64) error {
	rowRe := regexp.MustCompile(fmt.Sprintf(`#%d\b`, buildNumber))
	if _, err := sess.Wait(ctx, rowRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for #%d in builds list: %w", buildNumber, err)
	}
	selectedRe := regexp.MustCompile(fmt.Sprintf(`▸.*#%d\b`, buildNumber))
	return driver.PollObservation(ctx, driver.DefaultWaitTimeout, 300*time.Millisecond, func(ctx context.Context) (bool, error) {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return false, err
		}
		if selectedRe.MatchString(screen) {
			return true, nil
		}
		if err := sess.SendKeys(ctx, "k"); err != nil {
			return false, err
		}
		return false, nil
	})
}

func waitAndSelectMyRunsRow(ctx context.Context, sess DriverSession, jobDisplay string, buildNumber int64) error {
	rowRe := regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d\b`, regexp.QuoteMeta(jobDisplay), buildNumber))
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs row #%d", buildNumber), driver.PaneRegion("runs"),
		driver.PresentRegex(rowRe)); err != nil {
		return err
	}
	return driver.PollObservation(ctx, driver.DefaultWaitTimeout, 300*time.Millisecond, func(ctx context.Context) (bool, error) {
		_, err := sess.AssertNow(ctx, driver.CheckSpec{
			Region:  driver.PaneRegion("runs"),
			Clauses: []driver.Clause{driver.SelectedRegex(rowRe)},
		})
		if err == nil {
			return true, nil
		}
		if sendErr := sess.SendKeys(ctx, "k"); sendErr != nil {
			return false, sendErr
		}
		return false, nil
	})
}

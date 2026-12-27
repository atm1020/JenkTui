package main

import (
	"context"
	"fmt"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioJobStatesRecovery = "job-states-recovery"
	emptyJobName              = "smoke-tests"
	emptyJobPath              = "QA/smoke-tests"
	emptyJobParent            = "QA"
	unsupportedJobName        = "quick-health-check"
)

var (
	emptyJobCrumbRe     = regexp.MustCompile(`│\s+` + regexp.QuoteMeta("QA  smoke-tests") + `\s+(?:│\s+)?\? help\s*$`)
	unsupportedNoticeRe = regexp.MustCompile(`Navigation to .*quick-health-check.* is not supported`)
	pollFailureRe       = regexp.MustCompile(`Could not load pipeline runs:`)
	backReturnsRe       = regexp.MustCompile(`Back returns`)
)

func registerJobStatesScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioJobStatesRecovery,
		Routes: []string{
			"job-and-build/job-unsupported",
			"job-and-build/job-poll-failure",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Cold empty job (QA/smoke-tests), unsupported freestyle kind (quick-health-check) with Back/Forward, and controlled HTTP 403 failed poll on mobile-app with safe Back and recovery",
		Run:         runJobStatesRecovery,
	})
}

func runJobStatesRecovery(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}

	proxy, err := sc.StartFaultProxy()
	if err != nil {
		return fmt.Errorf("starting controlled fault proxy: %w", err)
	}

	up, err := sc.Start(ctx, WithJenkinsURL(proxy.URL()))
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	sess := sc.Session()
	serverRe := regexp.MustCompile(`Server\s+` + regexp.QuoteMeta(proxy.URL()))
	if _, err := sess.Wait(ctx, serverRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home screen did not show proxy server URL %q: %w", proxy.URL(), err)
	}

	// 1. Cold loading + empty job (QA/smoke-tests): require destination-specific readiness.
	if err := verifyEmptyJobState(ctx, sess, proxy.URL()); err != nil {
		return err
	}

	// 2. Unsupported freestyle kind (quick-health-check): verify Back and Forward.
	if err := verifyUnsupportedJobState(ctx, sess, proxy.URL()); err != nil {
		return err
	}

	// 3. Controlled failed poll (HTTP 403 on mobile-app wfapi/runs) + safe Back + recovery.
	return verifyPollFailureAndRecovery(ctx, sess, proxy)
}

func verifyEmptyJobState(ctx context.Context, sess DriverSession, serverURL string) error {
	if err := openJobViaGlobalSearch(ctx, sess, emptyJobName, emptyJobPath, emptyJobParent, emptyJobCrumbRe, 0); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying empty job readiness (No pipeline runs found)",
		driver.ScreenRegion(),
		driver.Present("QA  smoke-tests"),
		driver.Present("No pipeline runs found"),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "states-01-empty-job"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning home from empty job %s: %w", emptyJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, navHomeCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for home breadcrumb after empty job back: %w", err)
	}
	return mustWait(ctx, sess, "verifying home active after empty job back",
		driver.ScreenRegion(),
		driver.Present(serverURL),
		driver.Absent("No pipeline runs found"),
	)
}

func verifyUnsupportedJobState(ctx context.Context, sess DriverSession, serverURL string) error {
	searchDialog := driver.DialogRegion(navSearchTitle)
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search for %s: %w", unsupportedJobName, err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search dialog", searchDialog,
		driver.Present(navSearchTitle)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search input: %w", err)
	}
	if err := sess.Type(ctx, unsupportedJobName); err != nil {
		return fmt.Errorf("typing %q in Global Search: %w", unsupportedJobName, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting Global Search for %q: %w", unsupportedJobName, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 1 item result for %s: %w", unsupportedJobName, err)
	}
	if err := mustWait(ctx, sess, "waiting for selected "+unsupportedJobName+" row",
		searchDialog, driver.SelectedRegex(regexp.MustCompile(regexp.QuoteMeta(unsupportedJobName)))); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening unsupported job %s: %w", unsupportedJobName, err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search to close: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying unsupported navigation destination",
		driver.ScreenRegion(),
		driver.PresentRegex(unsupportedNoticeRe),
		driver.PresentRegex(backReturnsRe),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "states-02-unsupported-job"); err != nil {
		return err
	}

	// Back returns to Home and removes the unsupported message.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning from unsupported destination: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, navHomeCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for home breadcrumb after unsupported back: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying home active after unsupported back",
		driver.ScreenRegion(),
		driver.Present(serverURL),
		driver.AbsentRegex(unsupportedNoticeRe),
	); err != nil {
		return err
	}

	// Forward reopens the unsupported destination message.
	if err := sess.SendKeys(ctx, "]"); err != nil {
		return fmt.Errorf("navigating forward to unsupported destination: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying forward reopens unsupported destination",
		driver.ScreenRegion(),
		driver.PresentRegex(unsupportedNoticeRe),
		driver.PresentRegex(backReturnsRe),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning home after unsupported forward check: %w", err)
	}
	_, err := sess.WaitCrumb(ctx, navHomeCrumbRe, driver.DefaultWaitTimeout)
	return err
}

func verifyPollFailureAndRecovery(ctx context.Context, sess DriverSession, proxy *FaultProxy) error {
	buildInfo, err := fetchFixtureBuild(ctx, sess, navJobURLPath)
	if err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("Injecting controlled HTTP 403 on %s/wfapi/runs (healthy build #%d)", navJobURLPath, buildInfo.Number)); err != nil {
		return err
	}

	proxy.SetPathStatus(navJobURLPath+"/wfapi/runs", 403)
	if err := openJobViaGlobalSearch(ctx, sess, navJobName, navJobPath, navJobParent, navJobCrumbRe, 0); err != nil {
		proxy.Clear()
		return err
	}
	if err := mustWait(ctx, sess, "verifying startup poll failure replaces loading spinner",
		driver.ScreenRegion(),
		driver.PresentRegex(pollFailureRe),
		driver.PresentRegex(backReturnsRe),
		driver.AbsentRegex(navLoadingRe),
		driver.AbsentRegex(buildTokenRegex(buildInfo.Number)),
	); err != nil {
		proxy.Clear()
		return err
	}
	if err := snap(ctx, sess, "states-03-poll-failure"); err != nil {
		proxy.Clear()
		return err
	}

	// Safe return navigation via Back.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		proxy.Clear()
		return fmt.Errorf("returning home from poll failure: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, navHomeCrumbRe, driver.DefaultWaitTimeout); err != nil {
		proxy.Clear()
		return fmt.Errorf("waiting for home breadcrumb after poll failure back: %w", err)
	}

	// Clear the fault and reopen mobile-app to prove clean recovery.
	proxy.Clear()
	if err := sess.Note("Cleared HTTP 403 fault; verifying recovery on reopen"); err != nil {
		return err
	}
	if err := openJobViaGlobalSearch(ctx, sess, navJobName, navJobPath, navJobParent, navJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying recovery restores mobile-app stages",
		driver.ScreenRegion(),
		driver.Present("Checkout"),
		driver.AbsentRegex(pollFailureRe),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "states-04-poll-recovered")
}

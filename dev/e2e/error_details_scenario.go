package main

import (
	"context"
	"fmt"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioErrorDetailsDialogs = "error-details-dialogs"
	syntheticHTMLWarning        = "HTML may contain sensitive data"
	syntheticMissingBuildMarker = "SYNTHETIC_MISSING_BUILD_BODY_DO_NOT_RENDER"
	syntheticMissingBuildHTML   = "<!doctype html><html><head><title>Synthetic 404</title></head><body><h1>" + syntheticMissingBuildMarker + "</h1></body></html>"
	syntheticPlainErrBody       = "synthetic non-HTML trigger failure"
)

func registerErrorDetailsScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioErrorDetailsDialogs,
		Routes: []string{
			"error-details/open-deleted-build",
			"error-details/ordinary-error",
			"error-details/copy-html",
			"error-details/close",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Verify framed HTML 404 missing-build error (warning, copy HTML to isolated clipboard, no HTML rendering, Escape dismissal) and non-HTML error without copy action",
		Run:         runErrorDetailsDialogs,
	})
}

func runErrorDetailsDialogs(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}

	proxy, err := sc.StartFaultProxy()
	if err != nil {
		return fmt.Errorf("starting controlled fault proxy: %w", err)
	}

	// Isolate clipboard/display environment from the host so OSC 52 copy stays inside
	// the private detached tmux session.
	up, err := sc.Start(ctx,
		WithJenkinsURL(proxy.URL()),
		WithIsolatedNotifications(),
		WithConfigJSON(`{"poll_interval":3600,"notification":{"desktop_enabled":false,"sound_enabled":false}}`),
	)
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	sess := sc.Session()
	baseline, err := observeTriggerJob(ctx, sess, "error-details baseline")
	if err != nil {
		return err
	}
	err = validateTriggerBaseline(baseline)
	sc.RecordPrecondition("error-details fixture", "idle buildable mobile-app with successful build history", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	sc.RecordPrecondition("clipboard isolation", "DISPLAY/WAYLAND_DISPLAY unset, synthetic HTML only", "isolated", nil)

	buildNum := baseline.Builds[0].Number
	if err := openJobViaGlobalSearch(ctx, sess, navJobName, navJobPath, navJobParent, navJobCrumbRe, int(buildNum)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "error-00-job-before"); err != nil {
		return err
	}

	// 1. Missing-build synthetic HTML 404 + copy to isolated clipboard + Escape dismissal.
	if err := verifyMissingBuildHTMLError(ctx, sc, sess, proxy, buildNum); err != nil {
		proxy.Clear()
		return err
	}

	// 2. Non-HTML trigger error: framed dialog without warning or copy action.
	if err := verifyNonHTMLTriggerError(ctx, sc, sess, proxy, baseline); err != nil {
		proxy.Clear()
		return err
	}

	return nil
}

func verifyMissingBuildHTMLError(ctx context.Context, sc *ScenarioContext, sess DriverSession, proxy *FaultProxy, buildNum int64) error {
	buildPath := fmt.Sprintf("%s/%d/", navJobURLPath, buildNum)
	proxy.SetPathResponse(buildPath, 404, "text/html; charset=utf-8", syntheticMissingBuildHTML)
	defer proxy.Clear()

	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d with injected HTML 404: %w", buildNum, err)
	}

	dialogTitle := fmt.Sprintf("Failed to fetch build #%d", buildNum)
	dialog := driver.DialogRegion(dialogTitle)
	if err := mustWait(ctx, sess, "verifying framed HTML 404 error dialog", dialog,
		driver.Present("404"),
		driver.Present(syntheticHTMLWarning),
		driver.Present("copy HTML"),
		driver.Present("esc close"),
		driver.Absent(syntheticMissingBuildMarker),
		driver.Absent("HTML sent to clipboard."),
	); err != nil {
		return err
	}
	if err := assertErrorDialogSubtitle(ctx, sess, dialogTitle); err != nil {
		return err
	}
	if err := snap(ctx, sess, "error-01-html-404"); err != nil {
		return err
	}
	sc.RecordAssertion("missing-build HTML 404 dialog", "framed dialog with 404, warning, copy HTML, no rendered HTML", "observed", nil)

	// Exercise copy only with synthetic content and isolated terminal.
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return fmt.Errorf("pressing y to copy synthetic HTML: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying copy confirmation keeps dialog open", dialog,
		driver.Present("HTML sent to clipboard."),
		driver.Present(syntheticHTMLWarning),
		driver.Present("copy HTML"),
		driver.Absent(syntheticMissingBuildMarker),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "error-02-html-copied"); err != nil {
		return err
	}
	sc.RecordAssertion("HTML copy dispatch", "HTML sent to clipboard while dialog stays open", "observed", nil)

	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("dismissing HTML 404 error dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for HTML 404 error dialog to close: %w", err)
	}
	if err := snap(ctx, sess, "error-03-html-closed"); err != nil {
		return err
	}
	sc.RecordAssertion("HTML dialog dismissal", "dialog closed on Escape", "closed", nil)
	// Return to the job view if the failed build page stayed on the stack.
	if err := ensureBackOnMobileAppJob(ctx, sess); err != nil {
		return err
	}
	return nil
}

func verifyNonHTMLTriggerError(ctx context.Context, sc *ScenarioContext, sess DriverSession, proxy *FaultProxy, baseline triggerJob) error {
	proxy.SetPathResponse(navJobURLPath+"/build", 500, "text/plain; charset=utf-8", syntheticPlainErrBody)
	defer proxy.Clear()

	if err := openTriggerConfirmation(ctx, sess); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return fmt.Errorf("submitting trigger against non-HTML 500 fault: %w", err)
	}
	dialog := driver.DialogRegion("Failed to trigger build")
	if err := mustWait(ctx, sess, "verifying non-HTML error dialog has no copy action", dialog,
		driver.Present("500"),
		driver.Present("esc close"),
		driver.Absent("HTML may contain sensitive data"),
		driver.Absent("copy HTML"),
	); err != nil {
		return err
	}
	if err := assertErrorDialogSubtitle(ctx, sess, "Failed to trigger build"); err != nil {
		return err
	}
	if err := snap(ctx, sess, "error-04-non-html"); err != nil {
		return err
	}
	sc.RecordAssertion("non-HTML error dialog", "framed error without warning or copy HTML action", "observed", nil)

	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("dismissing non-HTML error dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for non-HTML error dialog to close: %w", err)
	}

	after, err := observeTriggerJob(ctx, sess, "Jenkins after non-HTML trigger error")
	if err != nil {
		return err
	}
	return validateTriggerCancellation(baseline, after)
}

func assertErrorDialogSubtitle(ctx context.Context, sess DriverSession, title string) error {
	re := regexp.MustCompile(`╭─ ` + regexp.QuoteMeta(title) + ` ─+ error ─╮`)
	return mustWait(ctx, sess, "verifying error dialog frame subtitle for "+title, driver.ScreenRegion(), driver.PresentRegex(re))
}

func ensureBackOnMobileAppJob(ctx context.Context, sess DriverSession) error {
	screen, err := sess.Screen(ctx)
	if err != nil {
		return err
	}
	if navJobCrumbRe.MatchString(screen) && regexp.MustCompile(`Checkout`).MatchString(screen) {
		return nil
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning to mobile-app job after failed build open: %w", err)
	}
	_, err = sess.WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout)
	return err
}

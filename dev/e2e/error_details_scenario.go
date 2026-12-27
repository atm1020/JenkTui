package main

import (
	"context"
	"fmt"
	"regexp"
	"time"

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
		Description: "Verify framed HTML 404 missing-build error (warning, exact OSC 52 HTML copy in private tmux buffer, no HTML rendering, Escape dismissal) and non-HTML error without copy action",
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

	// Isolate display/notification env and rely on the private tmux server's
	// set-clipboard on buffer to capture and verify the OSC 52 HTML copy payload.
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
	sc.RecordPrecondition("osc52 capture", "private detached tmux server with set-clipboard on, synthetic HTML only", "configured", nil)

	buildNum := baseline.Builds[0].Number
	if err := openJobViaGlobalSearch(ctx, sess, navJobName, navJobPath, navJobParent, navJobCrumbRe, int(buildNum)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "error-00-job-before"); err != nil {
		return err
	}

	// 1. Missing-build synthetic HTML 404 + copy to isolated tmux OSC 52 buffer + Escape dismissal.
	if err := verifyMissingBuildHTMLError(ctx, sc, sess, proxy, buildNum); err != nil {
		return err
	}

	// 2. Non-HTML trigger error: framed dialog without warning or copy action.
	return verifyNonHTMLTriggerError(ctx, sc, sess, proxy, baseline)
}

func verifyMissingBuildHTMLError(ctx context.Context, sc *ScenarioContext, sess DriverSession, proxy *FaultProxy, buildNum int64) error {
	// Target only the build details API request rather than every subpath under
	// /<build>/: loadBuild runs fetchBuildDetails and run.GetNode concurrently
	// under one cancellable context, so failing both triggers a product race
	// (ATM-75) where the stage-details error can preempt "Failed to fetch build #<id>".
	buildAPIPath := fmt.Sprintf("%s/%d/api/json", navJobURLPath, buildNum)
	proxy.SetPathResponse(buildAPIPath, 404, "text/html; charset=utf-8", syntheticMissingBuildHTML)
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

	// Exercise copy only with synthetic content and verify the exact OSC 52 payload
	// captured inside the private tmux server's paste buffer.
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
	bufReader, ok := sess.(interface {
		PasteBuffer(context.Context) (string, error)
	})
	if !ok {
		return fmt.Errorf("driver session %T does not expose PasteBuffer for OSC 52 payload verification", sess)
	}
	var gotClipboard string
	if err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, 200*time.Millisecond, func(ctx context.Context) (bool, error) {
		buf, err := bufReader.PasteBuffer(ctx)
		if err != nil {
			return false, nil
		}
		gotClipboard = buf
		return buf == syntheticMissingBuildHTML, nil
	}); err != nil {
		return fmt.Errorf("verifying OSC 52 copied HTML payload in private tmux buffer: got %q, want %q (%w)", gotClipboard, syntheticMissingBuildHTML, err)
	}
	if err := snap(ctx, sess, "error-02-html-copied"); err != nil {
		return err
	}
	sc.RecordAssertion("HTML copy payload", fmt.Sprintf("exact %d-byte synthetic HTML in private tmux buffer", len(syntheticMissingBuildHTML)), fmt.Sprintf("%d bytes matched", len(gotClipboard)), nil)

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
	return assertBackOnMobileAppJob(ctx, sess)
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

var mobileAppJobHeaderRe = regexp.MustCompile(`╭─ job ─ DevTeam .* Frontend .* mobile-app`)

func assertBackOnMobileAppJob(ctx context.Context, sess DriverSession) error {
	return mustWait(ctx, sess, "verifying return to mobile-app job view after error dialog dismissal", driver.ScreenRegion(), driver.PresentRegex(mobileAppJobHeaderRe))
}

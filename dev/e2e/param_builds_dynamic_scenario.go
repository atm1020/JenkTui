package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioParamBuildsDynamic = "param-builds-dynamic"
	dynRefJobName              = "dynamic-reference-summary"
	dynRefJobPath              = "Dynamic/dynamic-reference-summary"
	dynRefJobDisplay           = "Dynamic  dynamic-reference-summary"
	dynRefJobParent            = "Dynamic"
	dynRefJobURLPath           = "/job/Dynamic/job/dynamic-reference-summary"
	dynRefJobAPI               = dynRefJobURLPath + "/api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"
	dynRefDialogTitle          = "Build dynamic-reference-summary"
)

var (
	dynRefJobCrumbRe  = regexp.MustCompile(`Dynamic.*dynamic-reference-summary`)
	dynRefTriggeredRe = regexp.MustCompile(`Build triggered, polling started:.*dynamic-reference-summary`)
)

func runParamBuildsDynamic(ctx context.Context, sc *ScenarioContext) error {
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

	sess := sc.Session()
	baseline, err := observeJobState(ctx, sess, dynRefJobAPI, "dynamic-reference-summary baseline")
	if err != nil {
		return err
	}
	if err := validateParamJobIdle(baseline, dynRefJobPath); err != nil {
		return err
	}

	if err := openJobViaGlobalSearch(ctx, sess, dynRefJobName, dynRefJobPath, dynRefJobParent, dynRefJobCrumbRe, 0); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying dynamic-reference-summary job page ready",
		driver.ScreenRegion(),
		driver.Present(dynRefJobDisplay),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "dyn-01-job-ready"); err != nil {
		return err
	}

	if err := openParamForm(ctx, sess, dynRefDialogTitle, "ENV"); err != nil {
		return err
	}
	dialog := driver.DialogRegion(dynRefDialogTitle)

	// Wait for Active Choices and DynamicReferenceParameter resolution to finish.
	if err := mustWait(ctx, sess, "waiting for dynamic parameters to finish resolving",
		dialog,
		driver.Absent("loading choices"),
		driver.Present("ENV"),
		driver.Present("dev"),
		driver.Present("FEATURES"),
		driver.Present("PLAN_SUMMARY"),
		driver.Present("display-only; not sent with the build"),
		driver.Present("OPERATOR_NOTE"),
		driver.Present("Unsupported, entered as text: DynamicReferenceParameter"),
		driver.Present("CHECKLIST"),
		driver.Present("NOTIFY"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "dyn-02-resolved-dev"); err != nil {
		return err
	}

	// Cancel-with-edits check: change ENV to staging, Escape, verify no side effects and defaults restored.
	envPicker := driver.DialogRegion("ENV")
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening ENV picker for cancel check: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for ENV choices for cancel check", envPicker, driver.Present("staging")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "Enter"); err != nil {
		return fmt.Errorf("selecting staging ENV before cancel: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, envPicker, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for ENV picker to close before cancel: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying staging ENV visible before cancel", dialog, driver.Present("staging"), driver.Absent("loading choices")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("cancelling dynamic parameter form: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for dynamic parameter dialog to close on cancel: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for dynamic cancel toast", driver.FooterRegion(), driver.Present("Build trigger aborted")); err != nil {
		return err
	}
	afterCancel, err := observeJobState(ctx, sess, dynRefJobAPI, "Jenkins after dynamic param cancel")
	if err != nil {
		return err
	}
	if err := validateTriggerCancellation(baseline, afterCancel); err != nil {
		return fmt.Errorf("cancelling dynamic parameter form changed Jenkins: %w", err)
	}
	if err := assertTableRowCount(ctx, sess, "trigger_intents", 0); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}
	if err := openParamForm(ctx, sess, dynRefDialogTitle, "ENV"); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying dynamic defaults restored after cancel",
		dialog,
		driver.Absent("loading choices"),
		driver.Present("dev"),
		driver.Absent("staging"),
	); err != nil {
		return err
	}

	// Select search-v2 in FEATURES while ENV == dev.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to FEATURES: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening FEATURES picker on dev: %w", err)
	}
	featuresPicker := driver.DialogRegion("FEATURES")
	if err := mustWait(ctx, sess, "waiting for dev FEATURES choices including search-v2",
		featuresPicker,
		driver.Present("new-checkout"),
		driver.Present("search-v2"),
		driver.Present("dark-mode"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "Space", "Enter"); err != nil {
		return fmt.Errorf("selecting search-v2 on dev: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, featuresPicker, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for FEATURES picker to close: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying search-v2 selected under dev", dialog, driver.Present("search-v2")); err != nil {
		return err
	}
	if err := snap(ctx, sess, "dyn-03-search-v2-selected"); err != nil {
		return err
	}

	// Change controlling ENV from dev -> production and verify dependent refresh drops search-v2.
	if err := sess.SendKeys(ctx, "k"); err != nil {
		return fmt.Errorf("returning focus to ENV: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening ENV picker: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for ENV choices", envPicker, driver.Present("production")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "j", "Enter"); err != nil {
		return fmt.Errorf("selecting production ENV: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, envPicker, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for ENV picker to close: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for FEATURES refresh after ENV=production",
		dialog,
		driver.Present("production"),
		driver.Absent("loading choices"),
		driver.Absent("search-v2"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "dyn-04-production-obsolete-dropped"); err != nil {
		return err
	}

	// Open FEATURES picker under production: search-v2 must be absent; select dark-mode.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to refreshed FEATURES: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening refreshed FEATURES picker: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying obsolete search-v2 absent in production picker",
		featuresPicker,
		driver.Present("new-checkout"),
		driver.Present("dark-mode"),
		driver.Absent("search-v2"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "dyn-05-picker-no-search-v2"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "Space", "Enter"); err != nil {
		return fmt.Errorf("selecting dark-mode on production: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, featuresPicker, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for refreshed FEATURES picker to close: %w", err)
	}

	// Move past read-only PLAN_SUMMARY to OPERATOR_NOTE, enter non-sensitive note.
	const submittedNote = "verify-dyn"
	if err := sess.SendKeys(ctx, "Tab", "Tab"); err != nil {
		return fmt.Errorf("tabbing to OPERATOR_NOTE: %w", err)
	}
	if err := clearField(ctx, sess, 40); err != nil {
		return fmt.Errorf("clearing OPERATOR_NOTE: %w", err)
	}
	if err := sess.Type(ctx, submittedNote); err != nil {
		return fmt.Errorf("typing OPERATOR_NOTE: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying OPERATOR_NOTE updated", dialog, driver.Present(submittedNote)); err != nil {
		return err
	}

	// Move past read-only CHECKLIST to NOTIFY (bool) and toggle true -> false via default Toggle key (l/h).
	if err := sess.SendKeys(ctx, "Tab", "Tab", "l"); err != nil {
		return fmt.Errorf("toggling NOTIFY: %w", err)
	}
	if err := snap(ctx, sess, "dyn-06-ready-to-submit"); err != nil {
		return err
	}

	// Known product defect ATM-73: propagateChange re-resolves DynamicReferenceParameter
	// dependents, overwriting their fallback banner with "request failed". Capture the
	// assertion now so submit/Jenkins/SQLite checks below still execute, then return it
	// at the end under Scenario.Exception.
	_, refErr := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  dialog,
		Clauses: []driver.Clause{driver.Absent("request failed")},
	})

	// Submit through UI and verify Jenkins build parameters and SQLite tracking.
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("submitting dynamic parameter form: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for dynamic parameter dialog to close: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for dynamic build trigger toast",
		driver.FooterRegion(),
		driver.PresentRegex(dynRefTriggeredRe),
	); err != nil {
		return err
	}

	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + dynRefJobURLPath + "/"
	queueID, err := readParamTriggerReceipt(ctx, sess, jobURL, false)
	if err != nil {
		return err
	}
	build, err := waitForJobBuild(ctx, sess, dynRefJobAPI, baseline, queueID)
	if err != nil {
		return err
	}
	if build.Result != "SUCCESS" {
		return fmt.Errorf("dynamic param build #%d finished with %s, want SUCCESS", build.Number, build.Result)
	}

	details, err := observeParamBuildDetails(ctx, sess, fmt.Sprintf("%s/%d", dynRefJobURLPath, build.Number))
	if err != nil {
		return err
	}
	params := extractBuildParameters(details)
	wantParams := map[string]string{
		"ENV":           "production",
		"FEATURES":      "new-checkout,dark-mode",
		"OPERATOR_NOTE": submittedNote,
		"NOTIFY":        "false",
		// Recorded as UNAVAILABLE default fallback by Jenkins; omission of omitValueField
		// parameters is unit-tested in src/ui/components/dialogs/buildparams/buildparams_test.go:631.
		"PLAN_SUMMARY": "UNAVAILABLE",
		"CHECKLIST":    "UNAVAILABLE",
	}
	if err := validateSubmittedParameters(params, wantParams); err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("verified dynamic Jenkins build #%d params=%v result=%s", build.Number, params, details.Result)); err != nil {
		return err
	}
	if err := verifyParamTriggerPersistence(ctx, sess, dynRefJobDisplay, jobURL, build, false); err != nil {
		return err
	}
	return atScenarioCheck("dynamic-ref-no-request-failed", refErr)
}

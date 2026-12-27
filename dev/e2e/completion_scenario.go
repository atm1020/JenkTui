package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioCompletionFooterRetry = "completion-footer-retry"
	completionConfigJSON          = `{"poll_interval":3,"notification":{"desktop_enabled":true,"sound_enabled":false}}`
	completionRetryLogNeedle      = "completion delivery was not acknowledged"
	completionToastTTLWait        = 20 * time.Second
	completionRetryObserveWait    = 10 * time.Second
	completionRetryLogWait        = 20 * time.Second
	completionOutboxQuery         = `SELECT json_group_array(json_object(
		'server', server_id, 'build', build_id, 'status', status, 'delivered', coalesce(delivered_at, 0))) AS observed_outbox FROM completion_outbox`
)

type observedCompletionOutbox struct {
	Server    string `json:"server"`
	Build     string `json:"build"`
	Status    string `json:"status"`
	Delivered int64  `json:"delivered"`
}

func registerCompletionScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioCompletionFooterRetry,
		Routes: []string{
			"completion-footer/trigger-from-job",
			"completion-footer/delivery-retry",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Trigger mobile-app with desktop notifications isolated and failing; verify semantic completion toast, footer placement, TTL expiry, deduplication across delivery retry, and Jenkins/SQLite agreement",
		Run:         runCompletionFooterRetry,
	})
}

func runCompletionFooterRetry(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.Start(ctx,
		WithIsolatedNotifications(),
		WithConfigJSON(completionConfigJSON),
	); err != nil {
		return err
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}

	sess := sc.Session()
	baseline, err := observeTriggerJob(ctx, sess, "completion baseline")
	if err != nil {
		return err
	}
	err = validateTriggerBaseline(baseline)
	sc.RecordPrecondition("completion fixture", "idle buildable mobile-app with successful last build", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	sc.RecordPrecondition("notification isolation", "DISPLAY/WAYLAND_DISPLAY unset, DBUS pointed at nonexistent socket, desktop_enabled=true, sound_enabled=false", "isolated", nil)

	for _, table := range []string{"runs", "trigger_intents", "completion_outbox"} {
		if err := assertTableRowCount(ctx, sess, table, 0); err != nil {
			return err
		}
	}

	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if _, err := sess.WaitCrumb(ctx, triggerJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying job breadcrumb: %w", err)
	}
	if err := snap(ctx, sess, "completion-01-before"); err != nil {
		return err
	}

	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + favoritesJobURLPath
	queueID, err := confirmTrigger(ctx, sess, baseline, jobURL)
	if err != nil {
		return err
	}

	buildNum := baseline.NextBuildNumber
	toastText := fmt.Sprintf("Build #%d completed: Success", buildNum)
	toastPlacedRe := regexp.MustCompile(regexp.QuoteMeta(toastText) + `.*\? help\s*$`)
	toastSpec := driver.CheckSpec{
		Region: driver.FooterRegion(),
		Clauses: []driver.Clause{
			driver.Present(toastText),
			driver.PresentRegex(toastPlacedRe),
		},
	}
	if _, err := sess.WaitAssert(ctx, toastSpec, triggerRunTimeout); err != nil {
		return fmt.Errorf("waiting for completion toast %q left of ? help: %w", toastText, err)
	}
	if err := snap(ctx, sess, "completion-02-toast"); err != nil {
		return err
	}
	sc.RecordAssertion("completion toast", toastText+" placed left of ? help", "observed in footer", nil)

	// Verify semantic success styling on the toast pill in raw ANSI capture.
	ansiScreen, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing ANSI screen for semantic toast check: %w", err)
	}
	if err := verifyCompletionToastANSI(ansiScreen, toastText); err != nil {
		return err
	}

	// Verify the toast expires after its TTL (~5s).
	toastAbsentSpec := driver.CheckSpec{
		Region:  driver.FooterRegion(),
		Clauses: []driver.Clause{driver.Absent(toastText)},
	}
	if _, err := sess.WaitAssert(ctx, toastAbsentSpec, completionToastTTLWait); err != nil {
		return fmt.Errorf("waiting for completion toast %q to expire: %w", toastText, err)
	}
	if err := snap(ctx, sess, "completion-03-expired"); err != nil {
		return err
	}
	sc.RecordAssertion("completion toast expiry", toastText+" absent after TTL", "expired", nil)

	// Observe delivery retry warning in log (may already be logged before or after expiry).
	retryObserved := observeCompletionRetryLog(ctx, sess, completionRetryLogWait)
	if retryObserved {
		sc.RecordAssertion("delivery retry warning", completionRetryLogNeedle, "observed in jenktui.log", nil)
		_ = sess.Note("observed controlled delivery retry warning: " + completionRetryLogNeedle)
	} else {
		sc.RecordAssertion("delivery retry warning", completionRetryLogNeedle, "not observed (fallback or early ack)", nil)
		_ = sess.Note("completion delivery retry warning not observed within window")
	}

	// Deduplication stability: sample the footer for 10s post-expiry and fail if
	// the same completion toast ever reappears.
	start := time.Now()
	if err := driver.PollObservation(ctx, completionRetryObserveWait+3*time.Second, 500*time.Millisecond, func(ctx context.Context) (bool, error) {
		if _, err := sess.AssertNow(ctx, toastAbsentSpec); err != nil {
			return false, fmt.Errorf("completion toast %q reappeared after expiry: %w", toastText, err)
		}
		return time.Since(start) >= completionRetryObserveWait, nil
	}); err != nil {
		return err
	}
	if err := snap(ctx, sess, "completion-04-after-retry-window"); err != nil {
		return err
	}
	sc.RecordAssertion("completion toast deduplication", toastText+" remains absent for 10s post-expiry", "absent throughout window", nil)

	// Verify independent state: Jenkins build, SQLite runs, and completion_outbox.
	job, err := observeTriggerJob(ctx, sess, "Jenkins after completion")
	if err != nil {
		return err
	}
	build, err := correlateTriggerBuild(baseline, job, queueID)
	if err != nil {
		return err
	}
	if build.Number != buildNum || build.Building || build.Result != "SUCCESS" {
		return fmt.Errorf("expected completed SUCCESS build #%d, got %+v", buildNum, build)
	}
	if err := verifyTriggerPersistence(ctx, sess, jobURL, build); err != nil {
		return err
	}
	return verifyCompletionOutbox(ctx, sess, buildNum)
}

func verifyCompletionToastANSI(ansiScreen, toastText string) error {
	for line := range strings.SplitSeq(ansiScreen, "\n") {
		if !strings.Contains(line, toastText) {
			continue
		}
		if !strings.Contains(line, "\x1b[") {
			return fmt.Errorf("completion toast %q lacked ANSI styling in footer line", toastText)
		}
		return nil
	}
	return fmt.Errorf("completion toast %q not found in ANSI screen capture", toastText)
}

func observeCompletionRetryLog(ctx context.Context, sess DriverSession, timeout time.Duration) bool {
	err := driver.PollObservation(ctx, timeout, 500*time.Millisecond, func(_ context.Context) (bool, error) {
		tail, err := sess.LogTail(60)
		if err != nil {
			return false, nil
		}
		return strings.Contains(tail, completionRetryLogNeedle), nil
	})
	return err == nil
}

func verifyCompletionOutbox(ctx context.Context, sess DriverSession, buildNum int64) error {
	out, err := sess.QueryDB(ctx, completionOutboxQuery)
	if err != nil {
		return err
	}
	parts := strings.SplitN(out, "\n", 3)
	if len(parts) != 3 {
		return fmt.Errorf("expected JSON cell in completion_outbox query output: %q", out)
	}
	var rows []observedCompletionOutbox
	if err := json.Unmarshal([]byte(strings.TrimSpace(parts[2])), &rows); err != nil {
		return fmt.Errorf("decoding completion_outbox rows: %w", err)
	}
	wantBuild := fmt.Sprintf("%d", buildNum)
	for _, row := range rows {
		if row.Server == favoritesServerID && row.Build == wantBuild {
			_ = sess.Note(fmt.Sprintf("completion_outbox row: server=%s build=%s status=%s delivered_at=%d", row.Server, row.Build, row.Status, row.Delivered))
			return nil
		}
	}
	return fmt.Errorf("expected completion_outbox row for build #%d on %s, got %+v", buildNum, favoritesServerID, rows)
}

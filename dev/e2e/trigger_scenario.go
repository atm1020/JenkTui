package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	triggerJobAPI     = favoritesJobURLPath + "api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"
	triggerRunTimeout = 90 * time.Second
)

var triggerJobCrumb = regexp.MustCompile(`DevTeam.*Frontend.*mobile-app`)

type triggerBuild struct {
	Number   int64  `json:"number"`
	QueueID  int64  `json:"queueId"`
	Building bool   `json:"building"`
	Result   string `json:"result"`
}

type triggerJob struct {
	FullName        string         `json:"fullName"`
	Buildable       bool           `json:"buildable"`
	InQueue         bool           `json:"inQueue"`
	NextBuildNumber int64          `json:"nextBuildNumber"`
	Builds          []triggerBuild `json:"builds"`
}

func runTriggerMyRuns(ctx context.Context, sc *ScenarioContext) error {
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
	baseline, err := observeTriggerJob(ctx, sess, "trigger baseline")
	if err != nil {
		return err
	}
	err = validateTriggerBaseline(baseline)
	sc.RecordPrecondition("trigger fixture", "idle buildable canonical job with a successful last build", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "trigger_intents", 0); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if _, err := sess.WaitCrumb(ctx, triggerJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying exact job breadcrumb: %w", err)
	}
	if err := snap(ctx, sess, "trigger-before"); err != nil {
		return err
	}
	if err := cancelDefaultTrigger(ctx, sess, baseline); err != nil {
		return err
	}

	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + favoritesJobURLPath
	queueID, err := confirmTrigger(ctx, sess, baseline, jobURL)
	if err != nil {
		return err
	}
	if err := followTriggeredRun(ctx, sess, jobURL, baseline, queueID); err != nil {
		return err
	}
	return verifyMyRunsTriggerFeedback(ctx, sess, baseline.NextBuildNumber)
}

func observeTriggerJob(ctx context.Context, sess DriverSession, label string) (triggerJob, error) {
	return observeJobState(ctx, sess, triggerJobAPI, label)
}

func observeJobState(ctx context.Context, sess DriverSession, apiPath, label string) (triggerJob, error) {
	var job triggerJob
	body, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return job, fmt.Errorf("%s: %w", label, err)
	}
	if err := json.Unmarshal(body, &job); err != nil {
		return job, fmt.Errorf("decoding %s: %w", label, err)
	}
	// The driver records the HTTP status, not the response. Persist only the
	// explicitly selected fixture fields for the transcript and failure bundle.
	return job, sess.Note(fmt.Sprintf("%s: %+v", label, job))
}

func validateTriggerBaseline(job triggerJob) error {
	if job.FullName != favoritesJobPath || !job.Buildable || job.InQueue || len(job.Builds) == 0 {
		return fmt.Errorf("expected idle, buildable %s with build history: %+v", favoritesJobPath, job)
	}
	if job.Builds[0].Result != "SUCCESS" || job.NextBuildNumber <= job.Builds[0].Number {
		return fmt.Errorf("expected successful last build and a fresh next build number: %+v", job)
	}
	for _, build := range job.Builds {
		if build.Building || build.Result == "" {
			return fmt.Errorf("trigger fixture already has an unfinished build: %+v", build)
		}
	}
	return nil
}

func openTriggerConfirmation(ctx context.Context, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "C-b"); err != nil {
		return fmt.Errorf("opening trigger confirmation: %w", err)
	}
	check := triggerConfirmationSpec()
	return mustWait(ctx, sess, "verifying trigger question and safe default", check.Region, check.Clauses...)
}

func triggerConfirmationSpec() driver.CheckSpec {
	return driver.CheckSpec{Region: driver.DialogRegion("Confirm"), Clauses: []driver.Clause{
		driver.Present("Are you sure you want to trigger a new build for mobile-app?"),
		driver.HasStyle("No", driver.StyleMatcher{Emphasis: driver.EmphasisBold}),
		driver.HasStyle("Yes", driver.StyleMatcher{AbsentEmphasis: driver.EmphasisBold}),
	}}
}

func cancelDefaultTrigger(ctx context.Context, sess DriverSession, baseline triggerJob) error {
	if err := openTriggerConfirmation(ctx, sess); err != nil {
		return err
	}
	if err := snap(ctx, sess, "trigger-default-no"); err != nil {
		return err
	}
	// Enter exercises the default rather than bypassing it via the n shortcut.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("activating default trigger choice: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for cancelled dialog to close: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for abort feedback", driver.FooterRegion(), driver.Present("Build trigger aborted")); err != nil {
		return err
	}
	if err := snap(ctx, sess, "trigger-cancelled"); err != nil {
		return err
	}
	after, err := observeTriggerJob(ctx, sess, "Jenkins after default cancellation")
	if err != nil {
		return err
	}
	if err := validateTriggerCancellation(baseline, after); err != nil {
		return err
	}
	return assertTableRowCount(ctx, sess, "trigger_intents", 0)
}

func validateTriggerCancellation(before, after triggerJob) error {
	if before.FullName != after.FullName || after.InQueue || before.NextBuildNumber != after.NextBuildNumber || !slices.Equal(before.Builds, after.Builds) {
		return fmt.Errorf("cancelling the trigger changed Jenkins: before=%+v after=%+v", before, after)
	}
	return nil
}

const triggerReceiptQuery = `SELECT server_id, job_url, coalesce(queue_id, 0) AS queue_id FROM trigger_intents`

func confirmTrigger(ctx context.Context, sess DriverSession, baseline triggerJob, jobURL string) (int64, error) {
	if err := openTriggerConfirmation(ctx, sess); err != nil {
		return 0, err
	}
	// Recheck at the submission boundary, not just immediately after the abort.
	before, err := observeTriggerJob(ctx, sess, "Jenkins before confirmation")
	if err != nil {
		return 0, err
	}
	if err := validateTriggerCancellation(baseline, before); err != nil {
		return 0, err
	}
	if err := assertTableRowCount(ctx, sess, "trigger_intents", 0); err != nil {
		return 0, err
	}
	if err := sess.SendKeys(ctx, "y"); err != nil {
		return 0, fmt.Errorf("confirming trigger once: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return 0, fmt.Errorf("waiting for confirmed dialog to close: %w", err)
	}
	toast := regexp.MustCompile(`Build triggered, polling started: .*DevTeam.*Frontend.*mobile-app`)
	if err := mustWait(ctx, sess, "waiting for successful trigger feedback", driver.FooterRegion(), driver.PresentRegex(toast)); err != nil {
		return 0, err
	}
	if err := snap(ctx, sess, "trigger-accepted"); err != nil {
		return 0, err
	}
	return readTriggerReceipt(ctx, sess, jobURL)
}

func readTriggerReceipt(ctx context.Context, sess DriverSession, jobURL string) (int64, error) {
	out, err := sess.QueryDB(ctx, triggerReceiptQuery)
	if err != nil {
		return 0, err
	}
	return validateTriggerReceipt(out, jobURL)
}

func validateTriggerReceipt(out, jobURL string) (int64, error) {
	rows, err := parseTableRows(out)
	if err != nil {
		return 0, err
	}
	if len(rows) != 1 || len(rows[0]) != 3 || rows[0][0] != favoritesServerID || rows[0][1] != jobURL {
		return 0, fmt.Errorf("expected one trigger receipt for %s on Local, got %v", jobURL, rows)
	}
	id, err := strconv.ParseInt(rows[0][2], 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("missing Jenkins queue ID in trigger receipt: %v", rows[0])
	}
	return id, nil
}

// Find the only new run by comparing Jenkins history with the baseline and
// independently matching the queue ID persisted from the UI's trigger response.
func correlateTriggerBuild(baseline, current triggerJob, queueID int64) (triggerBuild, error) {
	if current.FullName != baseline.FullName {
		return triggerBuild{}, fmt.Errorf("unexpected Jenkins job %q, want %q", current.FullName, baseline.FullName)
	}
	if slices.Equal(current.Builds, baseline.Builds) && current.NextBuildNumber <= baseline.NextBuildNumber+1 {
		return triggerBuild{}, nil // Still queued or not yet visible as a build.
	}
	if len(current.Builds) != len(baseline.Builds)+1 || !slices.Equal(current.Builds[1:], baseline.Builds) {
		return triggerBuild{}, fmt.Errorf("expected exactly one build added to the Jenkins baseline: %+v", current)
	}
	build := current.Builds[0]
	if build.QueueID != queueID || build.Number != baseline.NextBuildNumber || current.NextBuildNumber != build.Number+1 || current.InQueue {
		return triggerBuild{}, fmt.Errorf("expected only build #%d from queue %d, got %+v (next=%d queued=%t)", baseline.NextBuildNumber, queueID, build, current.NextBuildNumber, current.InQueue)
	}
	return build, nil
}

func waitForTriggeredBuild(ctx context.Context, sess DriverSession, baseline triggerJob, queueID int64) (triggerBuild, error) {
	return waitForJobBuild(ctx, sess, triggerJobAPI, baseline, queueID)
}

func waitForJobBuild(ctx context.Context, sess DriverSession, apiPath string, baseline triggerJob, queueID int64) (triggerBuild, error) {
	var last triggerBuild
	err := driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		job, err := observeJobState(ctx, sess, apiPath, "Jenkins after confirmation")
		if err != nil {
			return false, err
		}
		last, err = correlateTriggerBuild(baseline, job, queueID)
		return last.Number > 0 && !last.Building && last.Result != "", err
	})
	if err != nil {
		return triggerBuild{}, fmt.Errorf("waiting for Jenkins build from queue %d (last build: %+v): %w", queueID, last, err)
	}
	return last, nil
}

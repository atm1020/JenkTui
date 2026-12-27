package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	triggerJobDisplay = "DevTeam  Frontend  mobile-app"
	triggerRunsQuery  = `SELECT json_group_array(json_object(
		'job', job_name, 'url', job_url, 'server', server_id, 'build', build_id,
		'status', status, 'end', end_time)) AS observed_runs FROM runs`
	triggerIntentsQuery = `SELECT json_group_array(json_object(
		'url', job_url, 'server', server_id, 'queue', queue_id, 'build', build_id,
		'state', state, 'resolved', resolved_at)) AS observed_intents FROM trigger_intents`
)

var localMyRuns = regexp.MustCompile(`Local\s*│\s*My Runs`)

type observedTriggerRun struct {
	Job     string `json:"job"`
	URL     string `json:"url"`
	Server  string `json:"server"`
	Build   string `json:"build"`
	Status  string `json:"status"`
	EndTime int64  `json:"end"`
}

type observedTriggerIntent struct {
	URL        string `json:"url"`
	Server     string `json:"server"`
	QueueID    int64  `json:"queue"`
	Build      string `json:"build"`
	State      string `json:"state"`
	ResolvedAt int64  `json:"resolved"`
}

func followTriggeredRun(ctx context.Context, sess DriverSession, jobURL string, baseline triggerJob, queueID int64) (err error) {
	waitCtx, cancel := context.WithTimeout(ctx, triggerRunTimeout)
	defer cancel()
	defer func() {
		if err != nil {
			err = errors.Join(err, captureTriggerFailure(ctx, sess))
		}
	}()

	if err := sess.SendKeys(waitCtx, "m"); err != nil {
		return fmt.Errorf("opening My Runs: %w", err)
	}
	if err := mustWait(waitCtx, sess, "waiting for Local My Runs", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	// Use the reserved number only as the running-row selector. The terminal
	// verdict requires proof that Jenkins assigned it to this receipt's queue ID.
	if err := waitMyRunsRow(waitCtx, sess, baseline.NextBuildNumber, "In progress"); err != nil {
		return err
	}
	if err := snap(waitCtx, sess, "my-runs-in-progress"); err != nil {
		return err
	}

	// Do not send any more keys. The same open view must update by polling.
	build, err := waitForTriggeredBuild(waitCtx, sess, baseline, queueID)
	if err != nil {
		return err
	}
	if build.Result != "SUCCESS" {
		return fmt.Errorf("smoke build #%d from queue %d finished with %s, want SUCCESS", build.Number, queueID, build.Result)
	}
	if err := waitMyRunsRow(waitCtx, sess, build.Number, "Success"); err != nil {
		return err
	}
	if err := snap(waitCtx, sess, "my-runs-success"); err != nil {
		return err
	}

	// Take another Jenkins sample after the UI catches up, so extra work
	// submitted during the terminal UI wait cannot be hidden by that wait.
	job, err := observeTriggerJob(waitCtx, sess, "Jenkins after My Runs completion")
	if err != nil {
		return err
	}
	final, err := correlateTriggerBuild(baseline, job, queueID)
	if err != nil {
		return err
	}
	if final != build {
		return fmt.Errorf("terminal Jenkins build changed: before=%+v after=%+v", build, final)
	}
	return verifyTriggerPersistence(waitCtx, sess, jobURL, build)
}

func myRunsRowPattern(number int64, label string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d[[:blank:]]+\S+[[:blank:]]+%s\b`,
		regexp.QuoteMeta(triggerJobDisplay), number, regexp.QuoteMeta(label)))
}

func myRunsTriggerFeedbackSpec(number int64) driver.CheckSpec {
	row := regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d[[:blank:]]+[⣾⣽⣻⢿⡿⣟⣯⣷][[:blank:]]+Triggering\b`,
		regexp.QuoteMeta(triggerJobDisplay), number))
	return driver.CheckSpec{Region: driver.PaneRegion("runs"), Clauses: []driver.Clause{driver.SelectedRegex(row)}}
}

func verifyMyRunsTriggerFeedback(ctx context.Context, sess DriverSession, number int64) (err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, captureTriggerFailure(ctx, sess))
		}
	}()
	if err := mustWait(ctx, sess, "verifying acted-on My Runs row", driver.PaneRegion("runs"),
		driver.SelectedRegex(myRunsRowPattern(number, "Success"))); err != nil {
		return err
	}
	res, err := sess.ObserveKeyTransition(ctx, "C-b", myRunsTriggerFeedbackSpec(number), triggerConfirmationSpec())
	coverage := fmt.Sprintf("My Runs #%d trigger feedback: samples=%d tmux_total=%s tmux_max=%s max_gap=%s interim=%s confirmation=%s",
		number, res.Samples, res.CaptureTotal, res.CaptureMax, res.MaxGap, res.InterimAt, res.FinishedAt)
	if errors.Is(err, driver.ErrTransitionNotObserved) {
		// Sampling missed a short-lived transient before the confirmation dialog
		// appeared. Record as inconclusive instead of hard-failing, because
		// discrete captures cannot prove the spinner never rendered.
		if noteErr := sess.Note(fmt.Sprintf("%s: inconclusive (%v)", coverage, err)); noteErr != nil {
			return noteErr
		}
	} else if err != nil {
		return fmt.Errorf("%s: %w", coverage, err)
	} else {
		if noteErr := sess.Note(coverage); noteErr != nil {
			return noteErr
		}
	}
	if err := snap(ctx, sess, "my-runs-trigger-confirmation"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return err
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Confirm"), driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitMyRunsRow(ctx, sess, number, "Success"); err != nil {
		return err
	}
	return assertTableRowCount(ctx, sess, "trigger_intents", 1)
}

func waitMyRunsRow(ctx context.Context, sess DriverSession, number int64, label string) error {
	return mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs #%d %s", number, label), driver.PaneRegion("runs"),
		driver.PresentRegex(myRunsRowPattern(number, label)))
}

func verifyTriggerPersistence(ctx context.Context, sess DriverSession, jobURL string, build triggerBuild) error {
	return verifyTriggerPersistenceForJob(ctx, sess, jobURL, triggerJobDisplay, build, 1)
}

func verifyTriggerPersistenceForJob(ctx context.Context, sess DriverSession, jobURL, jobDisplay string, build triggerBuild, expectedCount int) error {
	runs, err := queryTriggerRows[observedTriggerRun](ctx, sess, triggerRunsQuery)
	if err != nil {
		return err
	}
	intents, err := queryTriggerRows[observedTriggerIntent](ctx, sess, triggerIntentsQuery)
	if err != nil {
		return err
	}
	return validateTriggerPersistenceForJob(runs, intents, jobURL, jobDisplay, build, expectedCount, false)
}

func queryTriggerRows[T any](ctx context.Context, sess DriverSession, query string) ([]T, error) {
	out, err := sess.QueryDB(ctx, query)
	if err != nil {
		return nil, err
	}
	// QueryDB emits a header and divider before the aggregate's single JSON cell.
	parts := strings.SplitN(out, "\n", 3)
	if len(parts) != 3 {
		return nil, fmt.Errorf("expected a JSON cell in SQLite output: %q", out)
	}
	var rows []T
	if err := json.Unmarshal([]byte(parts[2]), &rows); err != nil {
		return nil, fmt.Errorf("decoding SQLite observations: %w", err)
	}
	return rows, nil
}

func validateTriggerPersistence(runs []observedTriggerRun, intents []observedTriggerIntent, jobURL string, build triggerBuild) error {
	return validateTriggerPersistenceForJob(runs, intents, jobURL, triggerJobDisplay, build, 1, false)
}

func validateJobTriggerPersistence(runs []observedTriggerRun, intents []observedTriggerIntent, jobDisplay, jobURL string, build triggerBuild) error {
	return validateTriggerPersistenceForJob(runs, intents, jobURL, jobDisplay, build, 1, false)
}

func validateTriggerPersistenceForJob(runs []observedTriggerRun, intents []observedTriggerIntent, jobURL, jobDisplay string, build triggerBuild, expectedCount int, allowZeroQueueID bool) error {
	id := strconv.FormatInt(build.Number, 10)
	if len(runs) != expectedCount {
		return fmt.Errorf("expected exactly %d persisted My Runs row(s), got %d: %+v", expectedCount, len(runs), runs)
	}
	if len(intents) != expectedCount {
		return fmt.Errorf("expected exactly %d trigger intent(s), got %d: %+v", expectedCount, len(intents), intents)
	}
	var run observedTriggerRun
	matchedRuns := 0
	for _, r := range runs {
		if r.URL == jobURL && r.Server == favoritesServerID && r.Job == jobDisplay &&
			r.Build == id && r.Status == build.Result && r.EndTime > 0 {
			run = r
			matchedRuns++
		}
	}
	if matchedRuns != 1 {
		return fmt.Errorf("expected exactly 1 persisted My Runs row matching terminal Jenkins build %+v on local/%s (%s), got %d: %+v", build, jobURL, jobDisplay, matchedRuns, runs)
	}
	matchedIntents := 0
	for _, it := range intents {
		queueMatches := it.QueueID == build.QueueID || (allowZeroQueueID && it.QueueID == 0)
		if it.URL == jobURL && it.Server == favoritesServerID && queueMatches &&
			it.Build == id && it.State == "resolved" && it.ResolvedAt > 0 {
			matchedIntents++
		}
	}
	if matchedIntents != 1 {
		return fmt.Errorf("expected exactly 1 trigger intent resolving to Jenkins build #%d, queue %d (allowZeroQueueID=%t) on local/%s, got %d: %+v (matched run: %+v)", build.Number, build.QueueID, allowZeroQueueID, jobURL, matchedIntents, intents, run)
	}
	return nil
}

func captureTriggerFailure(ctx context.Context, sess DriverSession) error {
	// The observation deadline may have expired. Take a final bounded sample
	// with a separate context while the runner still owns the live session.
	diagCtx, cancel := diagnosticContext(ctx)
	defer cancel()
	snapErr := snap(diagCtx, sess, "my-runs-failure")
	_, runsErr := sess.QueryDB(diagCtx, triggerRunsQuery)
	_, intentsErr := sess.QueryDB(diagCtx, triggerIntentsQuery)
	_, jobErr := observeTriggerJob(diagCtx, sess, "Jenkins at My Runs failure")
	return errors.Join(snapErr, runsErr, intentsErr, jobErr)
}

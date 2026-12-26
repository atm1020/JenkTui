package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/atm1020/jenktui/dev/driver"
)

const triggerJobAPI = favoritesJobURLPath + "api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"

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
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if _, err := sess.WaitCrumb(ctx, triggerJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying exact job breadcrumb: %w", err)
	}
	if err := snap(ctx, sess, "trigger-before"); err != nil {
		return err
	}
	return cancelDefaultTrigger(ctx, sess, baseline)
}

func observeTriggerJob(ctx context.Context, sess DriverSession, label string) (triggerJob, error) {
	var job triggerJob
	body, err := sess.Jenkins(ctx, triggerJobAPI)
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
	return mustWait(ctx, sess, "verifying trigger question and safe default", driver.DialogRegion("Confirm"),
		driver.Present("Are you sure you want to trigger a new build for mobile-app?"),
		driver.HasStyle("No", driver.StyleMatcher{Emphasis: driver.EmphasisBold}),
		driver.HasStyle("Yes", driver.StyleMatcher{AbsentEmphasis: driver.EmphasisBold}))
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

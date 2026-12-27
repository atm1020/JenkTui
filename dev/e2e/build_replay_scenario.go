package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioBuildActionsReplay = "build-actions-replay"

	artifactJobPath    = "DevTeam/Backend/artifact-generator"
	artifactJobName    = "artifact-generator"
	artifactJobURLPath = "/job/DevTeam/job/Backend/job/artifact-generator/"
	artifactJobAPI     = artifactJobURLPath + "api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"
	artifactJobDisplay = "DevTeam \ueab6 Backend \ueab6 artifact-generator"

	replayEditMarker = "atm63-replay-edit-marker"
)

var (
	artifactJobCrumb    = regexp.MustCompile(`DevTeam.*Backend.*artifact-generator`)
	replayHeaderLineRe  = regexp.MustCompile(`╭─ replay ─ .*artifact-generator #[0-9]+ · mainScript\.groovy`)
	replayLinesCountRe  = regexp.MustCompile(`[0-9]+ lines?`)
	replayEditedBadgeRe = regexp.MustCompile(`edited · [0-9]+ lines?`)
	replayScriptCrumbRe = regexp.MustCompile(`mainScript\.groovy`)
)

type buildCauseResponse struct {
	Number  int64  `json:"number"`
	Result  string `json:"result"`
	Actions []struct {
		Causes []struct {
			ShortDescription string `json:"shortDescription"`
		} `json:"causes"`
	} `json:"actions"`
}

func registerBuildReplayScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioBuildActionsReplay,
		Routes: []string{
			"build-actions/replay-from-job",
			"build-actions/replay-from-build",
			"build-actions/replay-from-my-runs",
			"build-actions/replay-submit",
			"build-actions/replay-edit",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Open Replay Script from job, build, and My Runs; submit original and non-interactively edited scripts; verify Jenkins causes, console marker, and local tracking",
		Run:         runBuildActionsReplay,
	})
}

func runBuildActionsReplay(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	editorScript := "#!/bin/sh\nawk '/Build complete\\./ { print; print \"                echo \\047" + replayEditMarker + "\\047\"; next } { print }' \"$1\" > \"$1.tmp\" && mv \"$1.tmp\" \"$1\"\n"
	editorPath, err := sc.PrepareEditorScript(editorScript)
	if err != nil {
		return err
	}
	if _, err := sc.Start(ctx, WithEditor(editorPath)); err != nil {
		return err
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}
	sess := sc.Session()

	baseline, err := observeJobState(ctx, sess, artifactJobAPI, "artifact-generator replay baseline")
	if err != nil {
		return err
	}
	err = validateCompletedJobBaseline(baseline, artifactJobPath)
	sc.RecordPrecondition("replay fixture", "idle buildable artifact-generator with a successful build", fmt.Sprintf("%+v", baseline), err)
	if err != nil {
		return err
	}
	sourceBuild := baseline.Builds[0].Number
	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + artifactJobURLPath

	if err := assertTableRowCount(ctx, sess, "trigger_intents", 0); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}

	if err := openJobViaGlobalSearch(ctx, sess, artifactJobName, artifactJobPath, "DevTeam » Backend", artifactJobCrumb, int(sourceBuild)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "replay-before"); err != nil {
		return err
	}

	// 1. Open Replay Script from job builds row, verify, and return.
	if err := openAndVerifyReplayView(ctx, sess, sourceBuild, "replay-from-job"); err != nil {
		return fmt.Errorf("replay-from-job: %w", err)
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("returning from replay-from-job view: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, artifactJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for job breadcrumb after replay-from-job: %w", err)
	}

	// 2. Open build page, open Replay Script from build page, and submit original script.
	if err := openSelectedBuildPage(ctx, sess, sourceBuild); err != nil {
		return err
	}
	if err := openAndVerifyReplayView(ctx, sess, sourceBuild, "replay-from-build"); err != nil {
		return fmt.Errorf("replay-from-build: %w", err)
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("submitting original replay: %w", err)
	}
	if err := waitReplayTriggeredToast(ctx, sess); err != nil {
		return err
	}
	if _, err := sess.WaitCrumb(ctx, artifactJobCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for job page after original replay submit: %w", err)
	}

	if err := verifyTriggerIntentCount(ctx, sess, jobURL, 1); err != nil {
		return fmt.Errorf("reading original replay receipt: %w", err)
	}
	origBuild, err := waitForReplayedBuild(ctx, sess, artifactJobAPI, baseline, "Jenkins after original replay")
	if err != nil {
		return err
	}
	if origBuild.Result != "SUCCESS" {
		return fmt.Errorf("original replay build #%d finished with %s, want SUCCESS", origBuild.Number, origBuild.Result)
	}
	if err := verifyReplayCause(ctx, sess, artifactJobURLPath, origBuild.Number, sourceBuild); err != nil {
		return err
	}

	// Open My Runs and verify original replay tracking.
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs after original replay: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Local My Runs", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs #%d Success", origBuild.Number), driver.PaneRegion("runs"),
		driver.PresentRegex(jobMyRunsRowPattern(artifactJobDisplay, origBuild.Number, "Success"))); err != nil {
		return err
	}
	if err := verifyReplayPersistence(ctx, sess, jobURL, origBuild, 1); err != nil {
		return err
	}
	if err := snap(ctx, sess, "replay-original-tracked"); err != nil {
		return err
	}

	// 3. Open Replay Script from My Runs row, edit via disposable EDITOR, and submit.
	baselineAfterOrig, err := observeJobState(ctx, sess, artifactJobAPI, "artifact-generator baseline before edited replay")
	if err != nil {
		return err
	}
	if err := openAndVerifyReplayView(ctx, sess, origBuild.Number, "replay-edit-before"); err != nil {
		return fmt.Errorf("replay-from-my-runs: %w", err)
	}
	if err := sess.SendKeys(ctx, "e"); err != nil {
		return fmt.Errorf("launching disposable editor from replay view: %w", err)
	}
	if _, err := sess.Wait(ctx, replayEditedBadgeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for edited badge after disposable editor returned: %w", err)
	}
	if _, err := sess.Wait(ctx, regexp.MustCompile(regexp.QuoteMeta(replayEditMarker)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for edited script marker %q in replay view: %w", replayEditMarker, err)
	}
	if err := snap(ctx, sess, "replay-edit-after"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("submitting edited replay: %w", err)
	}
	if err := waitReplayTriggeredToast(ctx, sess); err != nil {
		return err
	}

	if err := verifyTriggerIntentCount(ctx, sess, jobURL, 2); err != nil {
		return fmt.Errorf("reading edited replay receipt: %w", err)
	}
	editBuild, err := waitForReplayedBuild(ctx, sess, artifactJobAPI, baselineAfterOrig, "Jenkins after edited replay")
	if err != nil {
		return err
	}
	if editBuild.Result != "SUCCESS" {
		return fmt.Errorf("edited replay build #%d finished with %s, want SUCCESS", editBuild.Number, editBuild.Result)
	}
	if err := verifyReplayCause(ctx, sess, artifactJobURLPath, editBuild.Number, origBuild.Number); err != nil {
		return err
	}
	consoleBytes, err := sess.Jenkins(ctx, fmt.Sprintf("%s%d/consoleText", artifactJobURLPath, editBuild.Number))
	if err != nil {
		return fmt.Errorf("reading edited replay consoleText: %w", err)
	}
	if !strings.Contains(string(consoleBytes), replayEditMarker) {
		return fmt.Errorf("edited replay build #%d consoleText did not contain marker %q", editBuild.Number, replayEditMarker)
	}

	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs after edited replay: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Local My Runs after edited replay", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for My Runs #%d Success", editBuild.Number), driver.PaneRegion("runs"),
		driver.PresentRegex(jobMyRunsRowPattern(artifactJobDisplay, editBuild.Number, "Success"))); err != nil {
		return err
	}
	if err := verifyReplayPersistence(ctx, sess, jobURL, editBuild, 2); err != nil {
		return err
	}
	return snap(ctx, sess, "replay-edited-tracked")
}

func openSelectedBuildPage(ctx context.Context, sess DriverSession, buildNumber int64) error {
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d page: %w", buildNumber, err)
	}
	if _, err := sess.Wait(ctx, regexp.MustCompile(fmt.Sprintf(`Build #%d\b`, buildNumber)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Build #%d header: %w", buildNumber, err)
	}
	if _, err := sess.Wait(ctx, regexp.MustCompile(`Started by:`), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Build #%d details (Started by:): %w", buildNumber, err)
	}
	return nil
}

func openAndVerifyReplayView(ctx context.Context, sess DriverSession, expectedBuild int64, snapName string) error {
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("pressing r to open replay script: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, replayScriptCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for mainScript.groovy breadcrumb: %w", err)
	}
	headerRe := regexp.MustCompile(fmt.Sprintf(`╭─ replay ─ .*artifact-generator #%d · mainScript\.groovy`, expectedBuild))
	if _, err := sess.Wait(ctx, headerRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for replay view header for #%d: %w", expectedBuild, err)
	}
	if _, err := sess.Wait(ctx, replayLinesCountRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for loaded replay script line count: %w", err)
	}
	return snap(ctx, sess, snapName)
}

func waitReplayTriggeredToast(ctx context.Context, sess DriverSession) error {
	toast := regexp.MustCompile(`Build triggered, polling started: .*artifact-generator`)
	return mustWait(ctx, sess, "waiting for replay trigger toast", driver.FooterRegion(), driver.PresentRegex(toast))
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
	return job, sess.Note(fmt.Sprintf("%s: %+v", label, job))
}

func validateCompletedJobBaseline(job triggerJob, wantFullName string) error {
	if job.FullName != wantFullName || !job.Buildable || job.InQueue || len(job.Builds) == 0 {
		return fmt.Errorf("expected idle, buildable %s with build history: %+v", wantFullName, job)
	}
	if job.Builds[0].Result != "SUCCESS" || job.NextBuildNumber <= job.Builds[0].Number {
		return fmt.Errorf("expected successful last build and fresh next build number: %+v", job)
	}
	for _, b := range job.Builds {
		if b.Building || b.Result == "" {
			return fmt.Errorf("fixture %s already has an unfinished build: %+v", wantFullName, b)
		}
	}
	return nil
}

func verifyTriggerIntentCount(ctx context.Context, sess DriverSession, jobURL string, wantCount int) error {
	return driver.PollObservation(ctx, driver.DefaultWaitTimeout, 300*time.Millisecond, func(ctx context.Context) (bool, error) {
		out, err := sess.QueryDB(ctx, triggerReceiptQuery+" ORDER BY rowid ASC")
		if err != nil {
			return false, err
		}
		rows, err := parseTableRows(out)
		if err != nil {
			return false, err
		}
		if len(rows) < wantCount {
			return false, nil
		}
		if len(rows) != wantCount {
			return false, fmt.Errorf("expected %d trigger intent(s) for %s, got %d: %v", wantCount, jobURL, len(rows), rows)
		}
		last := rows[len(rows)-1]
		if len(last) != 3 || last[0] != favoritesServerID || last[1] != jobURL {
			return false, fmt.Errorf("unexpected trigger intent for %s on Local: %v", jobURL, last)
		}
		return true, nil
	})
}

func waitForReplayedBuild(ctx context.Context, sess DriverSession, apiPath string, baseline triggerJob, label string) (triggerBuild, error) {
	var last triggerBuild
	err := driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		job, err := observeJobState(ctx, sess, apiPath, label)
		if err != nil {
			return false, err
		}
		if len(job.Builds) == len(baseline.Builds) {
			return false, nil
		}
		// Reuse correlateTriggerBuild using the single new Jenkins build's own queue ID
		// because Jenkins replay does not return a Location queue header.
		last, err = correlateTriggerBuild(baseline, job, job.Builds[0].QueueID)
		return last.Number > 0 && !last.Building && last.Result != "", err
	})
	if err != nil {
		return triggerBuild{}, fmt.Errorf("waiting for replayed Jenkins build (last build: %+v): %w", last, err)
	}
	return last, nil
}

func verifyReplayPersistence(ctx context.Context, sess DriverSession, jobURL string, build triggerBuild, expectedCount int) error {
	return driver.PollObservation(ctx, driver.DefaultWaitTimeout, 500*time.Millisecond, func(ctx context.Context) (bool, error) {
		runs, err := queryTriggerRows[observedTriggerRun](ctx, sess, triggerRunsQuery)
		if err != nil {
			return false, err
		}
		intents, err := queryTriggerRows[observedTriggerIntent](ctx, sess, triggerIntentsQuery)
		if err != nil {
			return false, err
		}
		// Replay intents store queue_id=NULL (0), so match the resolved build ID.
		id := strconv.FormatInt(build.Number, 10)
		var normIntents []observedTriggerIntent
		for _, it := range intents {
			if it.Build == id && it.QueueID == 0 {
				it.QueueID = build.QueueID
			}
			normIntents = append(normIntents, it)
		}
		if validateErr := validateTriggerPersistenceForJob(runs, normIntents, jobURL, artifactJobDisplay, build, expectedCount); validateErr != nil {
			return false, nil
		}
		return true, nil
	})
}

func readLatestTriggerReceipt(ctx context.Context, sess DriverSession, jobURL string, wantCount int) (int64, error) {
	out, err := sess.QueryDB(ctx, triggerReceiptQuery+" ORDER BY rowid ASC")
	if err != nil {
		return 0, err
	}
	rows, err := parseTableRows(out)
	if err != nil {
		return 0, err
	}
	if len(rows) != wantCount {
		return 0, fmt.Errorf("expected %d trigger receipt(s) for %s, got %d: %v", wantCount, jobURL, len(rows), rows)
	}
	last := rows[len(rows)-1]
	if len(last) != 3 || last[0] != favoritesServerID || last[1] != jobURL {
		return 0, fmt.Errorf("unexpected trigger receipt for %s on Local: %v", jobURL, last)
	}
	id, err := strconv.ParseInt(last[2], 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("missing Jenkins queue ID in trigger receipt: %v", last)
	}
	return id, nil
}

func waitForJobBuildByQueueID(ctx context.Context, sess DriverSession, apiPath string, baseline triggerJob, queueID int64, label string) (triggerBuild, error) {
	var last triggerBuild
	err := driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		job, err := observeJobState(ctx, sess, apiPath, label)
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

func verifyReplayCause(ctx context.Context, sess DriverSession, jobURLPath string, newBuild, sourceBuild int64) error {
	body, err := sess.Jenkins(ctx, fmt.Sprintf("%s%d/api/json?tree=number,result,actions[causes[shortDescription]]", jobURLPath, newBuild))
	if err != nil {
		return fmt.Errorf("reading replay build #%d causes: %w", newBuild, err)
	}
	var parsed buildCauseResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fmt.Errorf("decoding replay build #%d causes: %w", newBuild, err)
	}
	want := fmt.Sprintf("Replayed #%d", sourceBuild)
	for _, action := range parsed.Actions {
		for _, cause := range action.Causes {
			if strings.Contains(cause.ShortDescription, want) {
				return nil
			}
		}
	}
	return fmt.Errorf("replay build #%d did not record cause %q: %+v", newBuild, want, parsed.Actions)
}

func jobMyRunsRowPattern(jobDisplay string, number int64, label string) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d[[:blank:]]+\S+[[:blank:]]+%s\b`,
		regexp.QuoteMeta(jobDisplay), number, regexp.QuoteMeta(label)))
}

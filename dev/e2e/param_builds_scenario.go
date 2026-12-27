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
	scenarioParamBuildsOrdinary = "param-builds-ordinary"
	allParamJobName             = "all-param-types"
	allParamJobPath             = "QA/all-param-types"
	allParamJobDisplay          = "QA  all-param-types"
	allParamJobParent           = "QA"
	allParamJobURLPath          = "/job/QA/job/all-param-types"
	allParamJobAPI              = allParamJobURLPath + "/api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]"
	allParamDialogTitle         = "Build all-param-types"
)

var (
	allParamJobCrumbRe   = regexp.MustCompile(`QA.*all-param-types`)
	allParamBuildCrumbRe = regexp.MustCompile(`QA.*all-param-types.*`)
	allParamTriggeredRe  = regexp.MustCompile(`Build triggered, polling started:.*all-param-types`)
)

type paramBuildAction struct {
	Parameters []paramBuildValue `json:"parameters"`
}

type paramBuildValue struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type paramBuildDetails struct {
	Number  int64              `json:"number"`
	QueueID int64              `json:"queueId"`
	Result  string             `json:"result"`
	Actions []paramBuildAction `json:"actions"`
}

func registerParamBuildScenarios(reg *Registry) error {
	if err := reg.Register(Scenario{
		ID: scenarioParamBuildsOrdinary,
		Routes: []string{
			"build-actions/params-from-job",
			"build-actions/params-from-build",
			"build-actions/params-from-my-runs",
			"build-actions/params-submit",
			"build-actions/params-cancel",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Ordinary parameterized build on QA/all-param-types: defaults, text/choice/bool/password fields, cancel without side effects, controlled Jenkins error, submit through UI with Jenkins and SQLite verification, and form open from build and My Runs",
		Run:         runParamBuildsOrdinary,
	}); err != nil {
		return err
	}
	return reg.Register(Scenario{
		ID: scenarioParamBuildsDynamic,
		Routes: []string{
			"trigger-and-my-runs/dynamic-params",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Dynamic Active Choices parameterized build on Dynamic/dynamic-reference-summary: dependent refresh after parent change drops obsolete option, submit with Jenkins (including UNAVAILABLE default recorded for omitValueField reference params) and SQLite verification; expected failure on ATM-73 (propagateChange re-resolves DynamicReferenceParameter)",
		Exception: &ScenarioException{
			Issue:   "ATM-73",
			Reason:  "propagateChange (src/ui/components/dialogs/buildparams/dynamic.go:215-242) does not skip DynamicReferenceParameter dependents, overwriting their fallback banner with \"request failed\" when a parent choice resolves or changes",
			Expires: "2027-03-27",
			Failure: &ExpectedAssertion{
				Check:  "dynamic-ref-no-request-failed",
				Region: `dialog("Build dynamic-reference-summary")`,
				Clause: `absent("request failed")`,
			},
		},
		Run: runParamBuildsDynamic,
	})
}

func runParamBuildsOrdinary(ctx context.Context, sc *ScenarioContext) error {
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

	baseline, err := observeJobState(ctx, sess, allParamJobAPI, "all-param-types baseline")
	if err != nil {
		return err
	}
	if err := validateParamJobIdle(baseline, allParamJobPath); err != nil {
		return err
	}

	if err := openJobViaGlobalSearch(ctx, sess, allParamJobName, allParamJobPath, allParamJobParent, allParamJobCrumbRe, 0); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying all-param-types job page ready",
		driver.ScreenRegion(),
		driver.Present(allParamJobDisplay),
		driver.AbsentRegex(navLoadingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-01-job-ready"); err != nil {
		return err
	}

	// 1. Open parameter form from job page, verify defaults, and cancel without side effects.
	if err := openAndCancelParamForm(ctx, sess, baseline); err != nil {
		return err
	}

	// 2. Reopen form and exercise string/text/bool/choice/password fields (non-sensitive values only).
	const (
		submittedAppName   = "verify-app"
		submittedChangelog = "release-note"
		submittedRegion    = "eu-west-1"
		submittedSecret    = "demo-val"
	)
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return err
	}
	if err := fillOrdinaryParamForm(ctx, sess, submittedAppName, submittedChangelog, submittedRegion, submittedSecret); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-02-form-filled"); err != nil {
		return err
	}

	// 3. Controlled Jenkins HTTP 500 error on buildWithParameters: verify error dialog and no build.
	proxy.SetPathStatus("buildWithParameters", 500)
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("submitting form under controlled HTTP 500: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for controlled trigger error dialog",
		driver.DialogRegion("Failed to trigger build"),
		driver.Present("500"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-03-trigger-error"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing trigger error dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Failed to trigger build"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for trigger error dialog to close: %w", err)
	}
	proxy.Clear()

	jobURL := strings.TrimRight(proxy.URL(), "/") + allParamJobURLPath + "/"
	afterErr, err := observeJobState(ctx, sess, allParamJobAPI, "Jenkins after controlled HTTP 500")
	if err != nil {
		return err
	}
	if err := validateTriggerCancellation(baseline, afterErr); err != nil {
		return fmt.Errorf("controlled HTTP 500 error changed Jenkins state: %w", err)
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}
	if err := verifyFailedTriggerIntent(ctx, sess, jobURL); err != nil {
		return err
	}

	// 4. Reopen form, fill again, and submit cleanly through the UI.
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return err
	}
	if err := fillOrdinaryParamForm(ctx, sess, submittedAppName, submittedChangelog, submittedRegion, submittedSecret); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-s"); err != nil {
		return fmt.Errorf("submitting ordinary parameter form: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion(allParamDialogTitle), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for parameter dialog to close on submit: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for parameterized build trigger toast",
		driver.FooterRegion(),
		driver.PresentRegex(allParamTriggeredRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-04-submitted"); err != nil {
		return err
	}

	queueID, err := readParamTriggerReceipt(ctx, sess, jobURL, true)
	if err != nil {
		return err
	}

	build, err := waitForJobBuild(ctx, sess, allParamJobAPI, baseline, queueID)
	if err != nil {
		return err
	}
	if build.Result != "SUCCESS" {
		return fmt.Errorf("ordinary param build #%d finished with %s, want SUCCESS", build.Number, build.Result)
	}

	details, err := observeParamBuildDetails(ctx, sess, fmt.Sprintf("%s/%d", allParamJobURLPath, build.Number))
	if err != nil {
		return err
	}
	params := extractBuildParameters(details)
	wantParams := map[string]string{
		"APP_NAME":     submittedAppName,
		"CHANGELOG":    submittedChangelog,
		"NOTIFY_SLACK": "false",
		"REGION":       submittedRegion,
	}
	if err := validateSubmittedParameters(params, wantParams); err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("verified Jenkins build #%d params=%v result=%s", build.Number, params, details.Result)); err != nil {
		return err
	}

	// Verify local SQLite tracking (runs + resolved trigger_intents + prior failed HTTP 500 intent).
	if err := verifyParamTriggerPersistence(ctx, sess, allParamJobDisplay, jobURL, build, true); err != nil {
		return err
	}

	// 5. Open the completed build page and verify Ctrl+B opens the parameter form (params-from-build).
	if err := verifyParamFormFromBuild(ctx, sess, int(build.Number)); err != nil {
		return err
	}

	// 6. Open My Runs and verify Ctrl+B opens the parameter form (params-from-my-runs).
	return verifyParamFormFromMyRuns(ctx, sess, build.Number)
}

func openParamForm(ctx context.Context, sess DriverSession, title, subtitle string) error {
	if err := sess.SendKeys(ctx, "C-b"); err != nil {
		return fmt.Errorf("opening parameter form %q: %w", title, err)
	}
	return mustWait(ctx, sess, fmt.Sprintf("waiting for %s dialog", title),
		driver.DialogRegion(title),
		driver.Present(subtitle),
	)
}

func openAndCancelParamForm(ctx context.Context, sess DriverSession, baseline triggerJob) error {
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return err
	}
	dialog := driver.DialogRegion(allParamDialogTitle)
	if err := mustWait(ctx, sess, "verifying ordinary parameter defaults",
		dialog,
		driver.Present("APP_NAME"),
		driver.Present("my-service"),
		driver.Present("CHANGELOG"),
		driver.Present("NOTIFY_SLACK"),
		driver.Present("REGION"),
		driver.Present("us-east-1"),
		driver.Present("SECRET_KEY"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-01b-defaults"); err != nil {
		return err
	}
	const draftAppName = "cancel-draft"
	if err := clearField(ctx, sess, 20); err != nil {
		return fmt.Errorf("clearing APP_NAME before cancel: %w", err)
	}
	if err := sess.Type(ctx, draftAppName); err != nil {
		return fmt.Errorf("typing draft APP_NAME before cancel: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying draft APP_NAME visible before cancel", dialog, driver.Present(draftAppName)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("cancelling parameter form: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for parameter dialog to close on cancel: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for cancel toast",
		driver.FooterRegion(),
		driver.Present("Build trigger aborted"),
	); err != nil {
		return err
	}
	after, err := observeJobState(ctx, sess, allParamJobAPI, "Jenkins after param form cancel")
	if err != nil {
		return err
	}
	if err := validateTriggerCancellation(baseline, after); err != nil {
		return fmt.Errorf("cancelling parameter form changed Jenkins: %w", err)
	}
	if err := assertTableRowCount(ctx, sess, "trigger_intents", 0); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}
	// Reopen and confirm edits were discarded and defaults restored.
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying defaults restored after cancel",
		dialog,
		driver.Present("my-service"),
		driver.Absent(draftAppName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing reopened parameter form: %w", err)
	}
	return sess.WaitRegionGone(ctx, dialog, driver.DefaultWaitTimeout)
}

func fillOrdinaryParamForm(ctx context.Context, sess DriverSession, appName, changelog, region, secret string) error {
	dialog := driver.DialogRegion(allParamDialogTitle)
	// APP_NAME (string): clear default "my-service" and type synthetic value.
	if err := clearField(ctx, sess, 20); err != nil {
		return fmt.Errorf("clearing APP_NAME: %w", err)
	}
	if err := sess.Type(ctx, appName); err != nil {
		return fmt.Errorf("typing APP_NAME: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying APP_NAME updated", dialog, driver.Present(appName)); err != nil {
		return err
	}

	// Move to CHANGELOG (text): clear default and type synthetic value.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to CHANGELOG: %w", err)
	}
	if err := clearField(ctx, sess, 80); err != nil {
		return fmt.Errorf("clearing CHANGELOG: %w", err)
	}
	if err := sess.Type(ctx, changelog); err != nil {
		return fmt.Errorf("typing CHANGELOG: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying CHANGELOG updated", dialog, driver.Present(changelog)); err != nil {
		return err
	}

	// Move to NOTIFY_SLACK (bool): toggle true -> false via default Toggle key (l/h).
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to NOTIFY_SLACK: %w", err)
	}
	if err := sess.SendKeys(ctx, "l"); err != nil {
		return fmt.Errorf("toggling NOTIFY_SLACK: %w", err)
	}

	// Move to REGION (choice): open picker with Enter, move to eu-west-1, confirm.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to REGION: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening REGION picker: %w", err)
	}
	picker := driver.DialogRegion("REGION")
	if err := mustWait(ctx, sess, "waiting for REGION picker", picker, driver.Present("eu-west-1")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("selecting next REGION choice: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("confirming REGION choice: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, picker, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for REGION picker to close: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying REGION updated", dialog, driver.Present(region)); err != nil {
		return err
	}

	// Move to SECRET_KEY (password): type non-sensitive synthetic value and verify all chars arrive masked.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("tabbing to SECRET_KEY: %w", err)
	}
	if err := sess.Type(ctx, secret); err != nil {
		return fmt.Errorf("typing SECRET_KEY: %w", err)
	}
	return mustWait(ctx, sess, "verifying SECRET_KEY masked (plaintext absent)",
		dialog,
		driver.Present(strings.Repeat("*", len(secret))),
		driver.Absent(secret),
	)
}

func clearField(ctx context.Context, sess DriverSession, count int) error {
	keys := make([]string, count)
	for i := range count {
		keys[i] = "BSpace"
	}
	return sess.SendKeys(ctx, keys...)
}

func verifyParamFormFromBuild(ctx context.Context, sess DriverSession, buildNum int) error {
	if err := waitJobBuildSelected(ctx, sess, buildNum); err != nil {
		// Move to top if another build is selected.
		if err := sess.SendKeys(ctx, "g"); err != nil {
			return fmt.Errorf("jumping to top build row: %w", err)
		}
		if err := waitJobBuildSelected(ctx, sess, buildNum); err != nil {
			return fmt.Errorf("expected build #%d selected on job page: %w", buildNum, err)
		}
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening build #%d page: %w", buildNum, err)
	}
	if _, err := sess.WaitCrumb(ctx, allParamBuildCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for build #%d breadcrumb: %w", buildNum, err)
	}
	if err := waitBuildLoaded(ctx, sess, buildNum); err != nil {
		return err
	}
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return fmt.Errorf("opening parameter form from build page: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying default form opened from build page",
		driver.DialogRegion(allParamDialogTitle),
		driver.Present("APP_NAME"),
		driver.Present("my-service"),
		driver.Present("us-east-1"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-05-from-build"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing parameter form opened from build page: %w", err)
	}
	return sess.WaitRegionGone(ctx, driver.DialogRegion(allParamDialogTitle), driver.DefaultWaitTimeout)
}

func verifyParamFormFromMyRuns(ctx context.Context, sess DriverSession, buildNum int64) error {
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Local My Runs", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	rowRe := regexp.MustCompile(fmt.Sprintf(`%s[[:blank:]]+#%d[[:blank:]]+\S+[[:blank:]]+Success\b`, regexp.QuoteMeta(allParamJobDisplay), buildNum))
	if err := mustWait(ctx, sess, "waiting for param build row in My Runs", driver.PaneRegion("runs"), driver.PresentRegex(rowRe)); err != nil {
		return err
	}
	if err := openParamForm(ctx, sess, allParamDialogTitle, "APP_NAME"); err != nil {
		return fmt.Errorf("opening parameter form from My Runs: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying default form opened from My Runs",
		driver.DialogRegion(allParamDialogTitle),
		driver.Present("APP_NAME"),
		driver.Present("my-service"),
		driver.Present("us-east-1"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "param-06-from-my-runs"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing parameter form opened from My Runs: %w", err)
	}
	return sess.WaitRegionGone(ctx, driver.DialogRegion(allParamDialogTitle), driver.DefaultWaitTimeout)
}

func observeParamBuildDetails(ctx context.Context, sess DriverSession, buildURLPath string) (paramBuildDetails, error) {
	var details paramBuildDetails
	body, err := sess.Jenkins(ctx, buildURLPath+"/api/json?tree=number,queueId,result,actions[parameters[name,value]]")
	if err != nil {
		return details, fmt.Errorf("fetching build details %s: %w", buildURLPath, err)
	}
	if err := json.Unmarshal(body, &details); err != nil {
		return details, fmt.Errorf("decoding build details %s: %w", buildURLPath, err)
	}
	return details, nil
}

func validateParamJobIdle(job triggerJob, wantFullName string) error {
	if job.FullName != wantFullName || !job.Buildable || job.InQueue {
		return fmt.Errorf("expected idle buildable %s, got %+v", wantFullName, job)
	}
	for _, b := range job.Builds {
		if b.Building || b.Result == "" {
			return fmt.Errorf("job %s already has unfinished build: %+v", wantFullName, b)
		}
	}
	return nil
}

func readParamTriggerReceipt(ctx context.Context, sess DriverSession, jobURL string, expectPriorFailed bool) (int64, error) {
	var receiptID int64
	err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, 250*time.Millisecond, func(ctx context.Context) (bool, error) {
		if !expectPriorFailed {
			out, err := sess.QueryDB(ctx, triggerReceiptQuery)
			if err != nil {
				return false, err
			}
			rows, err := parseTableRows(out)
			if err != nil {
				return false, err
			}
			if len(rows) == 0 {
				return false, nil
			}
			if len(rows) == 1 && len(rows[0]) == 3 && rows[0][2] == "0" {
				return false, nil
			}
			id, err := validateTriggerReceipt(out, jobURL)
			if err != nil {
				return false, err
			}
			receiptID = id
			return true, nil
		}
		intents, err := queryTriggerRows[observedTriggerIntent](ctx, sess, triggerIntentsQuery)
		if err != nil {
			return false, err
		}
		failed, active := splitTriggerIntents(intents)
		if len(failed) != 1 {
			return false, fmt.Errorf("expected 1 prior failed intent, got %+v", intents)
		}
		if len(active) == 0 {
			return false, nil
		}
		if len(active) != 1 {
			return false, fmt.Errorf("expected 1 active intent, got %+v", active)
		}
		if active[0].URL != jobURL || active[0].Server != favoritesServerID {
			return false, fmt.Errorf("unexpected trigger intent for %s on Local: %+v", jobURL, active[0])
		}
		if active[0].QueueID <= 0 {
			return false, nil
		}
		receiptID = active[0].QueueID
		return true, nil
	})
	if err != nil {
		return 0, fmt.Errorf("reading trigger receipt for %s: %w", jobURL, err)
	}
	return receiptID, nil
}

func splitTriggerIntents(intents []observedTriggerIntent) (failed, rest []observedTriggerIntent) {
	for _, intent := range intents {
		if intent.State == "failed" {
			failed = append(failed, intent)
		} else {
			rest = append(rest, intent)
		}
	}
	return failed, rest
}

func verifyFailedTriggerIntent(ctx context.Context, sess DriverSession, jobURL string) error {
	intents, err := queryTriggerRows[observedTriggerIntent](ctx, sess, triggerIntentsQuery)
	if err != nil {
		return err
	}
	if len(intents) != 1 {
		return fmt.Errorf("expected 1 failed trigger intent after HTTP 500, got %d: %+v", len(intents), intents)
	}
	got := intents[0]
	if got.URL != jobURL || got.Server != favoritesServerID || got.QueueID != 0 || got.Build != "" || got.State != "failed" || got.ResolvedAt <= 0 {
		return fmt.Errorf("unexpected failed trigger intent after HTTP 500 on local/%s: %+v", jobURL, got)
	}
	return nil
}

func verifyParamTriggerPersistence(ctx context.Context, sess DriverSession, jobDisplay, jobURL string, build triggerBuild, expectPriorFailed bool) error {
	return driver.PollObservation(ctx, 30*time.Second, time.Second, func(ctx context.Context) (bool, error) {
		runs, err := queryTriggerRows[observedTriggerRun](ctx, sess, triggerRunsQuery)
		if err != nil {
			return false, err
		}
		if len(runs) == 0 || runs[0].Status != build.Result || runs[0].EndTime <= 0 {
			return false, nil
		}
		intents, err := queryTriggerRows[observedTriggerIntent](ctx, sess, triggerIntentsQuery)
		if err != nil {
			return false, err
		}
		rest := intents
		if expectPriorFailed {
			var failed []observedTriggerIntent
			failed, rest = splitTriggerIntents(intents)
			if len(failed) != 1 {
				return false, fmt.Errorf("expected 1 failed intent from controlled HTTP 500, got %+v", intents)
			}
			f := failed[0]
			if f.URL != jobURL || f.Server != favoritesServerID || f.QueueID != 0 || f.Build != "" || f.ResolvedAt <= 0 {
				return false, fmt.Errorf("unexpected failed intent from controlled HTTP 500 on local/%s: %+v", jobURL, f)
			}
		}
		if len(rest) != 1 || rest[0].State != "resolved" || rest[0].ResolvedAt <= 0 {
			return false, nil
		}
		return true, validateJobTriggerPersistence(runs, rest, jobDisplay, jobURL, build)
	})
}

func extractBuildParameters(details paramBuildDetails) map[string]string {
	out := make(map[string]string)
	for _, action := range details.Actions {
		for _, p := range action.Parameters {
			out[p.Name] = fmt.Sprintf("%v", p.Value)
		}
	}
	return out
}

func validateSubmittedParameters(got, want map[string]string) error {
	for k, w := range want {
		v, ok := got[k]
		if !ok {
			return fmt.Errorf("missing parameter %q in Jenkins build (got=%v)", k, got)
		}
		if v != w {
			return fmt.Errorf("parameter %q = %q, want %q", k, v, w)
		}
	}
	return nil
}

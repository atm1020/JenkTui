package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioCrumbPreflight     = "crumb-preflight-flows"
	strictCrumbPath            = "/crumbIssuer/api/json"
	malformedCrumbPath         = "/crumbIssuer/api/json/api/json"
	syntheticUnavailableIssuer = "<!doctype html><html><head><title>404</title></head><body>Synthetic unavailable crumb issuer</body></html>"
)

var (
	replayScriptHeaderRe = regexp.MustCompile(`╭─ replay ─ .*mainScript\.groovy`)
	replayScriptLinesRe  = regexp.MustCompile(`[0-9]+ lines?`)
	replayTriggeredToast = regexp.MustCompile(`Build triggered, polling started`)
)

func registerCrumbPreflightScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioCrumbPreflight,
		Routes: []string{
			"crumb-preflight/trigger-from-job",
			"crumb-preflight/replay-from-job",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Verify strict /crumbIssuer/api/json preflight on trigger-from-job (normal issuer) and replay-from-job (unavailable HTML 404 issuer), checking non-sensitive request metadata and Jenkins/SQLite side effects",
		Run:         runCrumbPreflightFlows,
	})
}

func runCrumbPreflightFlows(ctx context.Context, sc *ScenarioContext) error {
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
	baseline, err := observeTriggerJob(ctx, sess, "crumb-preflight baseline")
	if err != nil {
		return err
	}
	err = validateTriggerBaseline(baseline)
	sc.RecordPrecondition("crumb-preflight fixture", "idle buildable mobile-app with successful build history", fmt.Sprintf("%+v", baseline), err)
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
		return fmt.Errorf("verifying mobile-app breadcrumb: %w", err)
	}

	// 1. Trigger-from-job with normal crumb issuer: strict /crumbIssuer/api/json GET + authenticated POST write.
	proxy.ResetRequests()
	jobURL := strings.TrimRight(proxy.URL(), "/") + favoritesJobURLPath
	queueID, err := confirmTrigger(ctx, sess, baseline, jobURL)
	if err != nil {
		return err
	}
	triggerReqs := proxy.Requests()
	if err := validatePreflightRequests(triggerReqs, 200, navJobURLPath+"/build", false); err != nil {
		return fmt.Errorf("trigger preflight request check: %w", err)
	}
	_ = sess.Note(formatRequestMetadataSummary("trigger preflight", triggerReqs))
	sc.RecordAssertion("trigger strict crumb preflight", "GET /crumbIssuer/api/json (200) + POST /build", "verified", nil)

	triggeredBuild, err := waitForTriggeredBuild(ctx, sess, baseline, queueID)
	if err != nil {
		return err
	}
	if triggeredBuild.Result != "SUCCESS" {
		return fmt.Errorf("triggered build #%d finished with %s, want SUCCESS", triggeredBuild.Number, triggeredBuild.Result)
	}
	if err := snap(ctx, sess, "crumb-01-trigger-done"); err != nil {
		return err
	}

	afterTrigger, err := observeTriggerJob(ctx, sess, "Jenkins after crumb-preflight trigger")
	if err != nil {
		return err
	}

	// 2. Replay-from-job with unavailable crumb issuer (synthetic HTML 404):
	//    must request exact /crumbIssuer/api/json once and still complete the crumbless write.
	proxy.ResetRequests()
	proxy.SetPathResponse(strictCrumbPath, 404, "text/html; charset=utf-8", syntheticUnavailableIssuer)
	defer proxy.Clear()

	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("opening replay script from job builds row: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for loaded replay script", driver.ScreenRegion(),
		driver.PresentRegex(replayScriptHeaderRe),
		driver.PresentRegex(replayScriptLinesRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "crumb-02-replay-loaded"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("submitting replay script against unavailable issuer: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for replay accepted toast", driver.FooterRegion(),
		driver.PresentRegex(replayTriggeredToast),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "crumb-03-replay-accepted"); err != nil {
		return err
	}
	replayReqs := proxy.Requests()
	if err := validatePreflightRequests(replayReqs, 404, "/replay/run", true); err != nil {
		return fmt.Errorf("replay unavailable-issuer request check: %w", err)
	}
	_ = sess.Note(formatRequestMetadataSummary("replay unavailable-issuer preflight", replayReqs))
	sc.RecordAssertion("replay unavailable-issuer preflight", "GET /crumbIssuer/api/json (404) + crumbless POST /replay/run", "verified", nil)

	// Verify independent side effects: replay created a second new build and persisted an intent.
	if err := waitForReplayBuild(ctx, sess, afterTrigger); err != nil {
		return err
	}
	return assertTableRowCount(ctx, sess, "trigger_intents", 2)
}

func validatePreflightRequests(reqs []FaultProxyRequest, wantCrumbStatus int, wantWriteSuffix string, expectCrumbless bool) error {
	var (
		crumbCount int
		crumbIdx   = -1
		writeIdx   = -1
	)
	for i, r := range reqs {
		if r.Path == malformedCrumbPath {
			return fmt.Errorf("malformed duplicated crumb URL observed: %s %s", r.Method, r.Path)
		}
		if r.Method == "GET" && r.Path == strictCrumbPath {
			crumbCount++
			if crumbIdx < 0 {
				crumbIdx = i
			}
			if !r.HasAuthHeader {
				return fmt.Errorf("crumb preflight GET %s lacked Authorization header", r.Path)
			}
			if r.Status != wantCrumbStatus {
				return fmt.Errorf("crumb preflight GET %s returned HTTP %d, want %d", r.Path, r.Status, wantCrumbStatus)
			}
		}
		if r.Method == "POST" && strings.HasSuffix(r.Path, wantWriteSuffix) {
			if writeIdx < 0 {
				writeIdx = i
			}
			if !r.HasAuthHeader {
				return fmt.Errorf("write POST %s lacked Authorization header", r.Path)
			}
			if expectCrumbless && r.HasCrumbHeader {
				return fmt.Errorf("expected crumbless write POST %s when issuer returned 404, but Jenkins-Crumb header was present", r.Path)
			}
			if !expectCrumbless && !r.HasCrumbHeader {
				return fmt.Errorf("expected Jenkins-Crumb header on write POST %s when issuer returned 200", r.Path)
			}
		}
	}
	if crumbCount != 1 {
		return fmt.Errorf("expected exactly 1 strict crumb preflight GET %s, saw %d in %d requests", strictCrumbPath, crumbCount, len(reqs))
	}
	if writeIdx < 0 {
		return fmt.Errorf("expected write POST ending in %q, saw none in %d requests", wantWriteSuffix, len(reqs))
	}
	if crumbIdx > writeIdx {
		return fmt.Errorf("expected crumb preflight GET (index %d) before write POST (index %d)", crumbIdx, writeIdx)
	}
	return nil
}

func formatRequestMetadataSummary(label string, reqs []FaultProxyRequest) string {
	var parts []string
	for _, r := range reqs {
		if r.Path == strictCrumbPath || strings.Contains(r.Path, "/build") || strings.Contains(r.Path, "/replay/run") {
			parts = append(parts, fmt.Sprintf("%s %s -> %d (auth=%t crumb=%t)", r.Method, r.Path, r.Status, r.HasAuthHeader, r.HasCrumbHeader))
		}
	}
	return label + ": " + strings.Join(parts, "; ")
}

func waitForReplayBuild(ctx context.Context, sess DriverSession, afterTrigger triggerJob) error {
	return driver.PollObservation(ctx, triggerRunTimeout, time.Second, func(ctx context.Context) (bool, error) {
		job, err := observeTriggerJob(ctx, sess, "Jenkins after replay")
		if err != nil {
			return false, err
		}
		if len(job.Builds) < len(afterTrigger.Builds)+1 {
			return false, nil
		}
		b := job.Builds[0]
		return b.Number >= afterTrigger.NextBuildNumber && !b.Building && b.Result != "", nil
	})
}

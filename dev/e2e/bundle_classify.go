package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

// ClassificationInput holds observable failure signals collected before teardown.
type ClassificationInput struct {
	OriginalError string
	DoctorReport  *driver.DoctorReport
	DoctorErr     error
	LogTail       string
	Events        []driver.RecordedEvent
	JenkinsState  jenkinsStateSnapshot
}

// ClassifyFailure infers a deterministic FailureClassification from observable
// signals. When no strong signal matches, it returns FailureCategoryUnknown.
func ClassifyFailure(in ClassificationInput) FailureClassification {
	errLower := strings.ToLower(in.OriginalError)
	logLower := strings.ToLower(in.LogTail)

	var failedChecks []string
	if in.DoctorReport != nil {
		for _, c := range in.DoctorReport.Checks {
			if !c.OK {
				failedChecks = append(failedChecks, c.Description)
			}
		}
	}
	checksLower := strings.ToLower(strings.Join(failedChecks, "\n"))

	// 1. Panic / fatal runtime crash.
	if signals := collectSignals(
		hasSubstr(errLower, "panic:", "panic detected"),
		hasSubstr(errLower, "fatal error", "fatal error in error"),
		hasSubstr(logLower, "panic:", "panic in jenktui.log"),
		hasSubstr(logLower, "fatal error", "fatal error in jenktui.log"),
		hasSubstr(checksLower, "no panic", "doctor failed panic check"),
	); len(signals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryPanic,
			Confidence: "high",
			Summary:    "application panicked or hit a fatal runtime error",
			Signals:    signals,
		}
	}

	// 2. Router invariant bug.
	if signals := collectSignals(
		hasSubstr(errLower, "router bug:", "router bug in error"),
		hasSubstr(logLower, "router bug:", "router bug in jenktui.log"),
		hasSubstr(checksLower, "no router bug", "doctor failed router bug check"),
	); len(signals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryRouterBug,
			Confidence: "high",
			Summary:    "application reported a router invariant bug",
			Signals:    signals,
		}
	}

	// 3. Dead app / exited process.
	deadEvent := slices.ContainsFunc(in.Events, func(ev driver.RecordedEvent) bool {
		return ev.Outcome == driver.OutcomeDead
	})
	if signals := collectSignals(
		hasSubstr(errLower, "app process exited", "ErrPaneDead"),
		hasSubstr(errLower, "pane_dead=1", "pane_dead=1"),
		hasSubstr(checksLower, "app process still running", "doctor reported process not running"),
		hasSubstr(checksLower, "pane_dead=1", "doctor reported pane_dead=1"),
		condSignal(deadEvent, "recorded event outcome=dead"),
	); len(signals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryDeadApp,
			Confidence: "high",
			Summary:    "JenkTui process exited before the scenario completed",
			Signals:    signals,
		}
	}

	// 4. Missing fixture / expected Jenkins job 404.
	var missingJobs []string
	for _, j := range in.JenkinsState.Jobs {
		if j.HTTPStatus == 404 {
			missingJobs = append(missingJobs, fmt.Sprintf("Jenkins job %s returned HTTP 404", j.Path))
		}
	}
	fixtureSignals := collectSignals(
		hasSubstr(errLower, "missing fixture", "error reports missing fixture"),
		hasSubstr(errLower, "fixture not found", "error reports fixture not found"),
		hasSubstr(errLower, "seed data", "error mentions seed data failure"),
		hasSubstr(checksLower, "seed data present", "doctor failed seed data check"),
		hasSubstr(errLower, "http 404", "error reports HTTP 404"),
	)
	fixtureSignals = append(fixtureSignals, missingJobs...)
	if len(fixtureSignals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryMissingFixture,
			Confidence: "high",
			Summary:    "required Jenkins fixture or seed job is missing",
			Signals:    fixtureSignals,
		}
	}

	// 5. Assertion failure (explicit assertion or expected != actual mismatch).
	assertEvent := slices.ContainsFunc(in.Events, func(ev driver.RecordedEvent) bool {
		return ev.Kind == driver.EventAssert && ev.Outcome == driver.OutcomeFailed
	})
	if signals := collectSignals(
		hasSubstr(errLower, "assertion failed", "error reports assertion failed"),
		condSignal(assertEvent, "recorded assert event failed"),
		hasSubstr(errLower, "expected ", "error contains expected vs actual mismatch"),
	); len(signals) > 0 && (strings.Contains(errLower, "assertion failed") || assertEvent || strings.Contains(errLower, "got ")) {
		return FailureClassification{
			Category:   FailureCategoryAssertion,
			Confidence: "high",
			Summary:    "scenario assertion did not match observed state",
			Signals:    signals,
		}
	}

	// 6. Timeout / deadline exceeded.
	timeoutEvent := slices.ContainsFunc(in.Events, func(ev driver.RecordedEvent) bool {
		return ev.Outcome == driver.OutcomeTimeout
	})
	if signals := collectSignals(
		hasSubstr(errLower, "timed out", "error reports timeout"),
		hasSubstr(errLower, "deadline exceeded", "context deadline exceeded"),
		condSignal(timeoutEvent, "recorded event outcome=timeout"),
	); len(signals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryTimeout,
			Confidence: "medium",
			Summary:    "wait or assertion timed out before expected state appeared",
			Signals:    signals,
		}
	}

	// 7. Environment / Jenkins connectivity or auth error.
	if signals := collectSignals(
		hasSubstr(errLower, "cannot reach jenkins", "Jenkins unreachable"),
		hasSubstr(errLower, "environment startup failed", "environment startup failed"),
		hasSubstr(errLower, "http 401", "Jenkins returned HTTP 401"),
		hasSubstr(errLower, "http 403", "Jenkins returned HTTP 403"),
		hasSubstr(errLower, "http 500", "Jenkins returned HTTP 500"),
		hasSubstr(errLower, "http 502", "Jenkins returned HTTP 502"),
		hasSubstr(errLower, "http 503", "Jenkins returned HTTP 503"),
	); len(signals) > 0 {
		return FailureClassification{
			Category:   FailureCategoryEnvironment,
			Confidence: "medium",
			Summary:    "environment or Jenkins service error prevented the scenario from running",
			Signals:    signals,
		}
	}

	// 8. Generic health check failure (no more specific signal above).
	if len(failedChecks) > 0 || in.DoctorErr != nil {
		var sigs []string
		for _, desc := range failedChecks {
			sigs = append(sigs, "doctor FAIL: "+desc)
		}
		if len(sigs) == 0 && in.DoctorErr != nil {
			sigs = append(sigs, "doctor error: "+in.DoctorErr.Error())
		}
		return FailureClassification{
			Category:   FailureCategoryHealthCheck,
			Confidence: "medium",
			Summary:    "post-drive health check failed",
			Signals:    sigs,
		}
	}

	return FailureClassification{
		Category:   FailureCategoryUnknown,
		Confidence: "low",
		Summary:    "failure could not be classified from observable signals",
	}
}

func hasSubstr(haystack, needle, label string) string {
	if strings.Contains(haystack, needle) {
		return label
	}
	return ""
}

func condSignal(ok bool, label string) string {
	if ok {
		return label
	}
	return ""
}

func collectSignals(items ...string) []string {
	var out []string
	for _, s := range items {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

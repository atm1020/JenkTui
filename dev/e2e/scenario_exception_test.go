package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestExceptionMetadata(t *testing.T) {
	now := time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	check := &ExpectedAssertion{Check: "selected-row", Region: `dialog("Favorites")`, Clause: `selected("mobile-app")`}
	for _, tc := range []struct {
		name string
		x    ScenarioException
		want string
	}{
		{"tracked skip", ScenarioException{Issue: "ATM-54", Reason: "fixture temporarily unavailable"}, ""},
		{"skip without issue", ScenarioException{Reason: "unavailable"}, "tracked issue ID"},
		{"skip without reason", ScenarioException{Issue: "ATM-54", Reason: " "}, "requires a reason"},
		{"active failure", ScenarioException{Issue: "ATM-54", Reason: "selection bug", Failure: check, Expires: "2026-08-25"}, ""},
		{"expiration required", ScenarioException{Issue: "ATM-54", Reason: "selection bug", Failure: check}, "valid expiration date"},
		{"invalid expiration", ScenarioException{Issue: "ATM-54", Reason: "selection bug", Failure: check, Expires: "2026-02-31"}, "valid expiration date"},
		{"expired today", ScenarioException{Issue: "ATM-54", Reason: "selection bug", Failure: check, Expires: "2026-08-24"}, "expired on"},
		{"expired skip", ScenarioException{Issue: "ATM-54", Reason: "unavailable", Expires: "2026-08-23"}, "expired on"},
		{"inexact scope", ScenarioException{Issue: "ATM-54", Reason: "selection bug", Expires: "2026-08-25", Failure: &ExpectedAssertion{Check: "selected-row", Region: "dialog(*)", Clause: "selected"}}, "exact check ID, region and clause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (Scenario{ID: "favorites", Exception: &tc.x}).validateException(now)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `scenario "favorites"`) {
				t.Fatalf("metadata error = %v, want scenario ID and %q", err, tc.want)
			}
		})
	}
}

func TestSuiteExceptionVerdicts(t *testing.T) {
	clause := driver.Present("mobile-app").Description()
	check := &ExpectedAssertion{Check: "selected-row", Region: `dialog("Favorites")`, Clause: clause}
	for _, tc := range []struct {
		name   string
		status coverageStatus
		change func(*ScenarioException, *driver.AssertError)
	}{
		{name: "known failure", status: coverageExpectedFailure},
		{name: "known failure joined", status: coverageExpectedFailure},
		{name: "unexpected pass", status: coverageUnexpectedPass},
		{name: "different check", status: coverageFailed},
		{name: "cleanup error", status: coverageFailed},
		{name: "unrelated error text", status: coverageFailed},
		{"different region", coverageFailed, func(_ *ScenarioException, e *driver.AssertError) { e.Spec.Region = driver.DialogRegion("Search") }},
		{"different clause", coverageFailed, func(_ *ScenarioException, e *driver.AssertError) { e.Failures[0].Clause = "different clause" }},
		{"additional clause", coverageFailed, func(_ *ScenarioException, e *driver.AssertError) {
			e.Failures = append(e.Failures, driver.ClauseFailure{})
		}},
		{"capture error", coverageFailed, func(_ *ScenarioException, e *driver.AssertError) { e.CaptureErr = errors.New("capture failed") }},
		{"dead pane", coverageFailed, func(_ *ScenarioException, e *driver.AssertError) { e.Err = driver.ErrPaneDead }},
		{"tracked skip", coverageSkipped, func(x *ScenarioException, _ *driver.AssertError) { x.Failure = nil }},
		{"expired", "", func(x *ScenarioException, _ *driver.AssertError) { x.Expires = "2000-01-01" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := ScenarioException{Issue: "ATM-54", Reason: "selection bug", Failure: check, Expires: time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)}
			assertion := &driver.AssertError{
				Err: driver.ErrAssertionFailed, Spec: driver.CheckSpec{Region: driver.DialogRegion("Favorites")},
				ResolvedRect: &driver.Rect{}, FramesChecked: 1, Failures: []driver.ClauseFailure{{Clause: clause}},
			}
			if tc.change != nil {
				tc.change(&x, assertion)
			}
			runCalls := 0
			sc := Scenario{
				ID: "favorites", Suite: "smoke", SeedProfile: SeedProfileSmoke, Routes: []string{"favorites/direct"}, Exception: &x,
				Run: func(_ context.Context, sc *ScenarioContext) error {
					runCalls++
					switch tc.name {
					case "known failure joined":
						return atScenarioCheck(check.Check, errors.Join(assertion, nil))
					case "unexpected pass":
						return atScenarioCheck(check.Check, nil)
					case "joined assert failure":
						return atScenarioCheck(check.Check, errors.Join(assertion, nil))
					case "different check":
						return atScenarioCheck("different-check", assertion)
					case "unrelated error text":
						return errors.New(atScenarioCheck(check.Check, assertion).Error())
					case "cleanup error":
						sc.DeferCleanup(func(context.Context) error { return errors.New("cleanup failed") })
					}
					return atScenarioCheck(check.Check, assertion)
				},
			}
			reg := testRegistry(t, sc)
			env := &fakeEnvBackend{}
			builds := 0
			runner := NewSuiteRunner(reg, SuiteConfig{
				RepoRoot: t.TempDir(), StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(), RunID: "exceptions",
				Builder: func(_ context.Context, _, out string) (string, error) { builds++; return out, nil }, Env: env,
			})
			report, err := runner.Run(t.Context())
			wantCalls := 1
			if tc.status == "" || tc.status == coverageSkipped {
				wantCalls = 0
			}
			if builds != wantCalls || env.startCalls != wantCalls || runCalls != wantCalls {
				t.Fatalf("build/start/run = %d/%d/%d, want each %d", builds, env.startCalls, runCalls, wantCalls)
			}
			if tc.status == "" {
				if err == nil || !strings.Contains(err.Error(), "expired on") {
					t.Fatalf("expired declaration error = %v", err)
				}
				return
			}
			wantOK := tc.status == coverageSkipped || tc.status == coverageExpectedFailure
			if (err == nil) != wantOK || report.Passed != wantOK || len(report.Scenarios) != 1 {
				t.Fatalf("suite verdict = %+v, error %v, want ok=%t with one result", report, err, wantOK)
			}
			observed, err := loadCoverageRun(report.EvidenceDir + "/summary.json")
			if err != nil {
				t.Fatal(err)
			}
			m, err := loadCoverageManifest(strings.NewReader(testCoverageManifest))
			if err != nil {
				t.Fatal(err)
			}
			overlay, err := buildCoverageReport(m, reg, observed)
			if err != nil {
				t.Fatal(err)
			}
			got := overlay.Routes[0].Scenarios[0]
			if got.Status != tc.status || got.Exception == nil || got.Exception.Issue != x.Issue {
				t.Fatalf("coverage result = %+v, want %s and issue %s", got, tc.status, x.Issue)
			}
		})
	}
}

func TestValidateSkippedChecks(t *testing.T) {
	now := time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	base := Scenario{
		ID:     "sample-scenario",
		Routes: []string{"favorites/open-key", "favorites/remove"},
	}
	for _, tc := range []struct {
		name   string
		checks []SkippedCheck
		want   string
	}{
		{"valid with route and expiry", []SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "flaky race", Expires: "2026-08-25", Routes: []string{"favorites/remove"}}}, ""},
		{"valid without expiry", []SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "flaky race"}}, ""},
		{"invalid check ID", []SkippedCheck{{Check: "Bad ID", Issue: "ATM-76", Reason: "flaky race"}}, "valid check ID"},
		{"duplicate check ID", []SkippedCheck{
			{Check: "tail-track", Issue: "ATM-76", Reason: "flaky race"},
			{Check: "tail-track", Issue: "ATM-77", Reason: "dup"},
		}, "repeats skipped check"},
		{"missing issue", []SkippedCheck{{Check: "tail-track", Reason: "flaky race"}}, "tracked issue ID"},
		{"missing reason", []SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "  "}}, "requires a reason"},
		{"expired today", []SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "flaky race", Expires: "2026-08-24"}}, "expired on"},
		{"unknown route", []SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "flaky race", Routes: []string{"other/route"}}}, "not owned by the scenario"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := base
			sc.SkippedChecks = tc.checks
			err := sc.validateSkippedChecks(now)
			if tc.want == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestSkippedCheckCoverageAndExecutor(t *testing.T) {
	skip := SkippedCheck{
		Check:   "tail-track",
		Issue:   "ATM-76",
		Reason:  "nondeterministic product race",
		Expires: time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly),
		Routes:  []string{"favorites/direct"},
	}
	sc := Scenario{
		ID:            "sample-skip-check",
		Suite:         FullSuiteName,
		SeedProfile:   SeedProfileSmoke,
		Routes:        []string{"favorites/direct", "favorites/palette"},
		SkippedChecks: []SkippedCheck{skip},
		Run: func(_ context.Context, ctx *ScenarioContext) error {
			if !ctx.SkipCheck("tail-track") {
				return errors.New("expected declared check to be skipped")
			}
			if ctx.SkipCheck("undeclared-check") {
				return errors.New("undeclared check must not be skipped")
			}
			return nil
		},
	}
	var out strings.Builder
	res := newIsolatedScenarioExecutor(nil)(context.Background(), ScenarioExecRequest{
		SuiteRunID:    "test-run",
		Index:         1,
		Scenario:      sc,
		SuiteStateDir: t.TempDir(),
		SuiteEvidDir:  t.TempDir(),
		Stdout:        &out,
	})
	if !res.Passed || len(res.SkippedChecks) != 1 || res.SkippedChecks[0].Check != "tail-track" {
		t.Fatalf("unexpected scenario result: %+v", res)
	}
	res.Routes = slices.Clone(sc.Routes)
	reg := NewRegistry()
	if err := reg.Register(sc); err != nil {
		t.Fatal(err)
	}
	m, err := loadCoverageManifest(strings.NewReader(testCoverageManifest))
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := buildCoverageReport(m, reg, &SuiteReport{RunID: "test-run", Passed: true, Scenarios: []ScenarioResult{res}})
	if err != nil {
		t.Fatal(err)
	}
	gotSkipped := overlay.Routes[0].Scenarios[0]
	if gotSkipped.Status != coverageSkipped || gotSkipped.Exception == nil || gotSkipped.Exception.Issue != "ATM-76" {
		t.Fatalf("skipped check route reported %+v, want skipped ATM-76", gotSkipped)
	}
	gotSibling := overlay.Routes[1].Scenarios[0]
	if gotSibling.Status != coveragePassed || gotSibling.Exception != nil {
		t.Fatalf("sibling route reported %+v, want passed without exception", gotSibling)
	}
	// If the scenario fails, the skipped check route must NOT mask the failure as skipped.
	failedRes := res
	failedRes.Passed = false
	failedRes.Error = "mandatory check failed"
	failedOverlay, err := buildCoverageReport(m, reg, &SuiteReport{RunID: "test-run", Passed: false, Scenarios: []ScenarioResult{failedRes}})
	if err != nil {
		t.Fatal(err)
	}
	if got := failedOverlay.Routes[0].Scenarios[0].Status; got != coverageFailed {
		t.Fatalf("failed scenario route reported %s, want failed", got)
	}
}

func TestUnusedOrTypoSkippedCheckFailsPassingScenario(t *testing.T) {
	runScenario := func(t *testing.T, declared []SkippedCheck, body func(context.Context, *ScenarioContext) error) ScenarioResult {
		t.Helper()
		sc := Scenario{
			ID:            "sample-unused-skip",
			Suite:         FullSuiteName,
			SeedProfile:   SeedProfileSmoke,
			Routes:        []string{"favorites/direct"},
			SkippedChecks: declared,
			Run:           body,
		}
		return newIsolatedScenarioExecutor(nil)(context.Background(), ScenarioExecRequest{
			SuiteRunID:    "test-run",
			Index:         1,
			Scenario:      sc,
			SuiteStateDir: t.TempDir(),
			SuiteEvidDir:  t.TempDir(),
		})
	}

	t.Run("typo in declared check name fails passing scenario", func(t *testing.T) {
		res := runScenario(t,
			[]SkippedCheck{{Check: "tail-trak", Issue: "ATM-76", Reason: "typo", Routes: []string{"favorites/direct"}}},
			func(_ context.Context, ctx *ScenarioContext) error {
				if ctx.SkipCheck("tail-track") {
					return errors.New("typo must not match real check ID")
				}
				return nil
			},
		)
		if res.Passed || !strings.Contains(res.Error, "tail-trak (ATM-76)") {
			t.Fatalf("result = %+v, want failure naming unused typo check tail-trak (ATM-76)", res)
		}
	})

	t.Run("declared skip never reached fails passing scenario", func(t *testing.T) {
		res := runScenario(t,
			[]SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "stale", Routes: []string{"favorites/direct"}}},
			func(_ context.Context, _ *ScenarioContext) error {
				return nil
			},
		)
		if res.Passed || !strings.Contains(res.Error, "tail-track (ATM-76)") {
			t.Fatalf("result = %+v, want failure naming unused check tail-track (ATM-76)", res)
		}
	})

	t.Run("failing before reaching skip preserves original failure", func(t *testing.T) {
		res := runScenario(t,
			[]SkippedCheck{{Check: "tail-track", Issue: "ATM-76", Reason: "flaky", Routes: []string{"favorites/direct"}}},
			func(_ context.Context, _ *ScenarioContext) error {
				return errors.New("earlier check failed")
			},
		)
		if res.Passed || res.Error != "earlier check failed" {
			t.Fatalf("result = %+v, want original error preserved", res)
		}
	})
}

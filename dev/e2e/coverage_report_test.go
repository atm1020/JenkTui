package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoverageReportPartialRun(t *testing.T) {
	m, err := loadCoverageManifest(strings.NewReader(testCoverageManifest))
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	const direct = "favorites/direct"
	run := &SuiteReport{RunID: "partial-run", Canceled: true}
	cases := []struct {
		id     string
		result *ScenarioResult
		want   coverageStatus
	}{
		{"passed", &ScenarioResult{Passed: true}, coveragePassed},
		{"failed", &ScenarioResult{Error: "assertion failed"}, coverageFailed},
		{"skipped", &ScenarioResult{Skipped: true}, coverageSkipped},
		{"expected-failure", &ScenarioResult{ExpectedFailure: true}, coverageExpectedFailure},
		{"unexpected-pass", &ScenarioResult{Passed: true, ExpectedFailure: true}, coverageUnexpectedPass},
		{"not-run", nil, coverageNotRun},
	}
	for _, tc := range cases {
		reg.MustRegister(Scenario{
			ID: tc.id, Suite: "smoke", SeedProfile: SeedProfileSmoke, Routes: []string{direct},
			Run: func(context.Context, *ScenarioContext) error { return nil },
		})
		if tc.result != nil {
			tc.result.ID, tc.result.Suite, tc.result.Routes = tc.id, "smoke", []string{direct}
			// Run result order must not affect report order.
			run.Scenarios = append([]ScenarioResult{*tc.result}, run.Scenarios...)
		}
	}
	got, err := buildCoverageReport(m, reg, run)
	if err != nil {
		t.Fatal(err)
	}
	if got.Run == nil || got.Run.Passed || !got.Run.Canceled || len(got.Routes) != 2 {
		t.Fatalf("unexpected report: %+v", got)
	}
	if len(got.Routes[0].Scenarios) != len(cases) {
		t.Fatalf("direct route: %+v", got.Routes[0])
	}
	for i, tc := range cases {
		if want := (coverageResult{ID: tc.id, Suite: "smoke", Status: tc.want}); got.Routes[0].Scenarios[i] != want {
			t.Errorf("scenario %s: got %+v, want %+v", tc.id, got.Routes[0].Scenarios[i], want)
		}
	}
	if row := got.Routes[1]; row.RouteID != "palette" || row.Status != coverageMissing || len(row.Scenarios) != 0 {
		t.Errorf("a passed direct route must not count for the palette: %+v", row)
	}
}

func TestCoverageReportRejectsStaleOrConflictingResults(t *testing.T) {
	reg := defaultRegistry()
	m, err := loadCoverageManifest(strings.NewReader(defaultCoverageRoutes))
	if err != nil {
		t.Fatal(err)
	}
	sc := reg.byID[scenarioFavoritesLifecycle]
	current := ScenarioResult{ID: sc.ID, Suite: sc.Suite, Routes: sc.Routes, Passed: true}
	for _, tc := range []struct {
		name       string
		results    []ScenarioResult
		diagnostic string
	}{
		{"unknown ID", []ScenarioResult{{ID: "removed"}}, "stale"},
		{"old suite", []ScenarioResult{{ID: sc.ID, Suite: "removed", Routes: sc.Routes}}, "stale"},
		{"old route mapping", []ScenarioResult{{ID: sc.ID, Suite: sc.Suite, Routes: []string{"favorites/open-key"}}}, "stale"},
		{"legacy summary", []ScenarioResult{{ID: sc.ID, Suite: sc.Suite}}, "stale"},
		{"duplicate result", []ScenarioResult{current, current}, "duplicate"},
		{"conflicting result", []ScenarioResult{{ID: sc.ID, Suite: sc.Suite, Routes: sc.Routes, Passed: true, Skipped: true}}, "conflicting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildCoverageReport(m, reg, &SuiteReport{RunID: "test-run", Scenarios: tc.results})
			if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("error = %v, want %q", err, tc.diagnostic)
			}
		})
	}
}

func TestCoverageCLI(t *testing.T) {
	reg := defaultRegistry()
	sc := reg.byID[scenarioFavoritesLifecycle]
	summary := filepath.Join(t.TempDir(), "summary.json")
	writeSummaryFile(filepath.Dir(summary), SuiteReport{
		RunID: "test-run", Passed: true,
		Scenarios: []ScenarioResult{{ID: sc.ID, Suite: sc.Suite, Routes: sc.Routes, Passed: true}},
	})
	deps := cliDeps{builder: func(context.Context, string, string) (string, error) {
		t.Fatal("offline coverage must not build the app")
		return "", nil
	}}
	invoke := func(wantCode int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := runCLIWithDeps(context.Background(), args, reg, deps, &out, &stderr); code != wantCode {
			t.Fatalf("exit = %d, want %d: %s", code, wantCode, stderr.String())
		}
		return out.String()
	}
	for _, tc := range []struct {
		format string
		args   []string
	}{
		{"text", []string{"-coverage"}},
		{"json", []string{"-coverage", "-format", "json", "-summary", summary}},
	} {
		out := invoke(0, tc.args...)
		if out != invoke(0, tc.args...) {
			t.Errorf("%s output changed across identical invocations", tc.format)
		}
		if tc.format == "text" {
			if !strings.Contains(out, "favorites/open-key:") || !strings.Contains(out, "registered/not-run: favorites-lifecycle (suite: smoke)") ||
				!strings.Contains(out, "favorites/open-palette:") || !strings.Contains(out, "registered/not-run: search-shortcuts-palette-scope (suite: full)") ||
				!strings.Contains(out, "trigger-and-my-runs/trigger-from-my-runs:") || !strings.Contains(out, "planned/missing") || strings.Contains(out, "passed:") {
				t.Error("text inventory did not show expected Favorites and My Runs routes without a pass")
			}
			continue
		}
		var report coverageReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		if report.Run == nil || report.Run.ID != "test-run" {
			t.Fatalf("missing run metadata: %+v", report.Run)
		}
		want := map[string]coverageStatus{
			"favorites/open-key": coveragePassed, "favorites/open-palette": coverageNotRun,
			"trigger-and-my-runs/trigger-from-job": coverageNotRun, "trigger-and-my-runs/trigger-from-my-runs": coverageMissing,
		}
		for _, row := range report.Routes {
			id := row.FeatureID + "/" + row.RouteID
			if status, ok := want[id]; ok {
				got := row.Status
				if len(row.Scenarios) > 0 {
					got = row.Scenarios[0].Status
				}
				if got != status {
					t.Errorf("%s: %s, want %s", id, got, status)
				}
				delete(want, id)
			}
		}
		if len(want) != 0 {
			t.Errorf("routes absent: %v", want)
		}
	}
	invoke(2, "-coverage", "-suite", "smoke")
	invoke(2, "-format", "json")
	invoke(2, "-coverage", "-format", "csv")
	if err := os.WriteFile(summary, []byte(`{"run_id":"test-run"} null`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := invoke(1, "-coverage", "-summary", summary); out != "" {
		t.Errorf("invalid summary produced output: %q", out)
	}
}

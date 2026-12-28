package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

type coverageStatus string

const (
	coverageMissing         coverageStatus = "planned/missing"
	coverageNotRun          coverageStatus = "registered/not-run"
	coveragePassed          coverageStatus = "passed"
	coverageFailed          coverageStatus = "failed"
	coverageSkipped         coverageStatus = "skipped"
	coverageExpectedFailure coverageStatus = "expected-failure"
	coverageUnexpectedPass  coverageStatus = "unexpected-pass"
)

func (s ScenarioResult) status() coverageStatus {
	switch {
	case s.Skipped:
		return coverageSkipped
	case s.Passed && s.ExpectedFailure:
		return coverageUnexpectedPass
	case s.ExpectedFailure:
		return coverageExpectedFailure
	case s.Passed:
		return coveragePassed
	default:
		return coverageFailed
	}
}

type coverageReport struct {
	Version int           `json:"version"`
	Run     *coverageRun  `json:"run,omitempty"`
	Routes  []coverageRow `json:"routes"`
}

type coverageRun struct {
	ID       string `json:"id"`
	Passed   bool   `json:"passed"`
	Canceled bool   `json:"canceled"`
}

type coverageRow struct {
	FeatureID string           `json:"feature_id"`
	RouteID   string           `json:"route_id"`
	Recipe    string           `json:"recipe"`
	Entry     string           `json:"entry"`
	Outcome   string           `json:"outcome"`
	Status    coverageStatus   `json:"status,omitempty"` // A gap with no scenario to report.
	Scenarios []coverageResult `json:"scenarios"`
}

type coverageResult struct {
	ID        string             `json:"id"`
	Suite     string             `json:"suite"`
	Status    coverageStatus     `json:"status"`
	Exception *ScenarioException `json:"exception,omitempty"`
}

func loadCoverageRun(path string) (*SuiteReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var run SuiteReport
	d := json.NewDecoder(f)
	if err := d.Decode(&run); err != nil {
		return nil, fmt.Errorf("decode suite summary: %w", err)
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return nil, fmt.Errorf("suite summary must contain exactly one JSON object")
	}
	return &run, nil
}

func buildCoverageReport(m coverageManifest, reg *Registry, run *SuiteReport) (coverageReport, error) {
	byRoute, err := m.scenariosByRoute(reg)
	if err != nil {
		return coverageReport{}, err
	}
	report := coverageReport{Version: 1}
	results := make(map[string]ScenarioResult)
	if run != nil {
		if !suiteRunIDPattern.MatchString(run.RunID) {
			return report, fmt.Errorf("suite summary has invalid run ID %q", run.RunID)
		}
		report.Run = &coverageRun{ID: run.RunID, Passed: run.Passed, Canceled: run.Canceled}
		for _, result := range run.Scenarios {
			sc, ok := reg.byID[result.ID]
			if !ok || sc.Suite != result.Suite || !sameRoutes(sc.Routes, result.Routes) {
				return report, fmt.Errorf("stale suite summary: scenario %q has an unknown ID or mismatched suite/routes; rerun with the current registry", result.ID)
			}
			if _, duplicate := results[result.ID]; duplicate || (result.Skipped && (result.Passed || result.ExpectedFailure)) {
				return report, fmt.Errorf("suite summary has duplicate or conflicting result for %q", result.ID)
			}
			results[result.ID] = result
		}
	}

	for _, feature := range m.Features {
		for _, route := range feature.Routes {
			id := feature.ID + "/" + route.ID
			row := coverageRow{
				FeatureID: feature.ID, RouteID: route.ID,
				Recipe: ".agents/skills/verify-jenktui/features/" + feature.ID + ".md",
				Entry:  route.Entry, Outcome: route.Outcome, Scenarios: []coverageResult{},
			}
			for _, sc := range byRoute[id] {
				result := coverageResult{ID: sc.ID, Suite: sc.Suite, Status: coverageNotRun, Exception: sc.Exception}
				if skip := skippedCheckForRoute(sc.SkippedChecks, id); skip != nil && result.Exception == nil {
					result.Exception = &ScenarioException{Issue: skip.Issue, Reason: skip.Reason, Expires: skip.Expires}
				}
				if observed, ok := results[sc.ID]; ok {
					result.Status = observed.status()
					result.Exception = observed.Exception
					if skip := skippedCheckForRoute(observed.SkippedChecks, id); skip != nil && result.Status == coveragePassed {
						result.Status = coverageSkipped
						result.Exception = &ScenarioException{Issue: skip.Issue, Reason: skip.Reason, Expires: skip.Expires}
					}
				}
				row.Scenarios = append(row.Scenarios, result)
			}
			if len(row.Scenarios) == 0 {
				row.Status = coverageMissing
			}
			report.Routes = append(report.Routes, row)
		}
	}
	return report, nil
}

func sameRoutes(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func writeCoverageReport(w io.Writer, format, summaryPath string, reg *Registry) error {
	m, err := loadCoverageManifest(strings.NewReader(defaultCoverageRoutes))
	if err != nil {
		return err
	}
	var run *SuiteReport
	if summaryPath != "" {
		run, err = loadCoverageRun(summaryPath)
		if err != nil {
			return err
		}
	}
	report, err := buildCoverageReport(m, reg, run)
	if err != nil {
		return err
	}
	if format == "json" {
		d := json.NewEncoder(w)
		d.SetIndent("", "  ")
		return d.Encode(report)
	}
	var text strings.Builder
	if report.Run == nil {
		fmt.Fprintln(&text, "E2E route inventory (no run evidence; not Go code coverage)")
	} else {
		fmt.Fprintf(&text, "E2E route report for %s (suite passed=%t, canceled=%t; not Go code coverage)\n",
			report.Run.ID, report.Run.Passed, report.Run.Canceled)
	}
	var feature string
	for _, row := range report.Routes {
		if row.FeatureID != feature {
			feature = row.FeatureID
			fmt.Fprintf(&text, "\n%s (%s)\n", feature, row.Recipe)
		}
		fmt.Fprintf(&text, "  %s/%s: %s → %s\n", feature, row.RouteID, row.Entry, row.Outcome)
		if row.Status != "" {
			fmt.Fprintf(&text, "    %s\n", row.Status)
		}
		for _, sc := range row.Scenarios {
			fmt.Fprintf(&text, "    %s: %s (suite: %s)\n", sc.Status, sc.ID, sc.Suite)
			if x := sc.Exception; x != nil {
				fmt.Fprintf(&text, "      exception %s: %s\n", x.Issue, x.Reason)
				if x.Expires != "" {
					fmt.Fprintf(&text, "      expires: %s UTC\n", x.Expires)
				}
			}
		}
	}
	_, err = io.WriteString(w, text.String())
	return err
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

// TestFailureBundleDemonstrations proves offline that assertion, dead-app, and
// missing-fixture failures each produce a complete, sanitized, correctly
// classified failure bundle with no false green.
func TestFailureBundleDemonstrations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		scenario Scenario
		factory  func(cfg driver.Config, runID string) (DriverSession, error)
		wantCat  FailureCategory
		wantErr  string
	}{
		{
			name: "assertion failure",
			scenario: Scenario{
				ID: "demo-assertion", RecipeID: "recipe-demo-assert", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(ctx context.Context, sc *ScenarioContext) error {
					if _, err := sc.Start(ctx); err != nil {
						return err
					}
					sc.RecordPrecondition("home-ready", "home", "home", nil)
					err := fmt.Errorf("assertion failed: expected Build #42 SUCCESS, got FAILURE")
					sc.RecordAssertion("build-result", "Build #42 SUCCESS", "Build #42 FAILURE", err)
					return err
				},
			},
			factory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newFakeDriverSession(cfg, runID)
				s.screen = "Build #42 FAILURE\nadmin · Local │ home\n"
				return s, nil
			},
			wantCat: FailureCategoryAssertion,
			wantErr: "assertion failed",
		},
		{
			name: "dead app failure",
			scenario: Scenario{
				ID: "demo-dead-app", RecipeID: "recipe-demo-dead", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(ctx context.Context, sc *ScenarioContext) error {
					if _, err := sc.Start(ctx); err != nil {
						return err
					}
					sc.RecordPrecondition("home-ready", "home", "home", nil)
					return fmt.Errorf("wait failed: %w", driver.ErrPaneDead)
				},
			},
			factory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newFakeDriverSession(cfg, runID)
				s.doctorFn = func(call int) (driver.DoctorReport, error) {
					if call == 1 {
						return driver.DoctorReport{Checks: []driver.DoctorCheck{{OK: true, Description: "healthy before"}}}, nil
					}
					return driver.DoctorReport{
						Checks: []driver.DoctorCheck{{OK: false, Description: "app process still running (pane_dead=1)"}},
					}, driver.ErrDoctorFailed
				}
				return s, nil
			},
			wantCat: FailureCategoryDeadApp,
			wantErr: "app process exited",
		},
		{
			name: "missing fixture failure",
			scenario: Scenario{
				ID: "demo-missing-fix", RecipeID: "recipe-demo-fixture", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(ctx context.Context, sc *ScenarioContext) error {
					if _, err := sc.Start(ctx); err != nil {
						return err
					}
					err := errors.New("missing fixture: /job/QA/job/smoke-tests HTTP 404")
					sc.RecordPrecondition("fixture-smoke-tests", "HTTP 200", "HTTP 404", err)
					return err
				},
			},
			factory: func(cfg driver.Config, runID string) (DriverSession, error) {
				fake := newFakeDriverSession(cfg, runID)
				return &bundleTestSession{
					fakeDriverSession: fake,
					logTail:           "Starting JenkTui\n",
					jenkinsFn: func(path string) ([]byte, error) {
						if strings.Contains(path, "smoke-tests") {
							return nil, errors.New("GET /job/QA/job/smoke-tests/api/json: HTTP 404")
						}
						return []byte(`{"mode":"NORMAL"}`), nil
					},
				}, nil
			},
			wantCat: FailureCategoryMissingFixture,
			wantErr: "missing fixture",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := testRegistry(t, tc.scenario)
			report, err := NewSuiteRunner(reg, SuiteConfig{
				RepoRoot:       t.TempDir(),
				StateRoot:      t.TempDir(),
				EvidenceRoot:   t.TempDir(),
				RunID:          "e2e-demo",
				Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
				Env:            &fakeEnvBackend{},
				SessionFactory: tc.factory,
			}).Run(context.Background())

			if err == nil || report.Passed {
				t.Fatalf("expected failure (no false green), got report.Passed=%v err=%v", report.Passed, err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
			if len(report.Scenarios) != 1 || report.Scenarios[0].Passed {
				t.Fatalf("scenario result should fail: %+v", report.Scenarios)
			}

			bundleDir := filepath.Join(report.Scenarios[0].EvidenceDir, BundleDirName)
			manifest, mErr := ReadFailureManifest(filepath.Join(bundleDir, bundleManifestFile))
			if mErr != nil {
				t.Fatalf("ReadFailureManifest failed: %v", mErr)
			}
			if manifest.Classification.Category != tc.wantCat {
				t.Fatalf("classification=%q (signals=%v), want %q", manifest.Classification.Category, manifest.Classification.Signals, tc.wantCat)
			}
			if manifest.Scenario.RecipeID != tc.scenario.RecipeID {
				t.Errorf("recipe_id=%q, want %q", manifest.Scenario.RecipeID, tc.scenario.RecipeID)
			}
			for _, rel := range []string{"summary.md", "events.json", "diagnostics/health.json", "screens/failure.txt", "screens/failure.ansi"} {
				if _, statErr := os.Stat(filepath.Join(bundleDir, rel)); statErr != nil {
					t.Errorf("missing expected artifact %s: %v", rel, statErr)
				}
			}
		})
	}
}

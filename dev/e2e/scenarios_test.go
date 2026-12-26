package main

import (
	"context"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestDefaultHomeScenariosRunIndependentlyInEitherOrderOffline(t *testing.T) {
	t.Parallel()

	orders := [][]string{
		{scenarioHomeAuthenticated, scenarioHomeRestartState},
		{scenarioHomeRestartState, scenarioHomeAuthenticated},
	}

	for _, order := range orders {
		t.Run(strings.Join(order, "_then_"), func(t *testing.T) {
			t.Parallel()

			reg := defaultRegistry()
			env := &fakeEnvBackend{}
			runner := NewSuiteRunner(reg, SuiteConfig{
				RepoRoot:     t.TempDir(),
				StateRoot:    t.TempDir(),
				EvidenceRoot: t.TempDir(),
				Selection:    Selection{ScenarioIDs: order},
				Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
				Env:          env,
				SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
					return newInteractiveHomeFakeSession(cfg, runID, "2.541.2"), nil
				},
			})

			report, err := runner.Run(context.Background())
			if err != nil {
				t.Fatalf("Run(%v) failed: %v", order, err)
			}
			if !report.Passed || len(report.Scenarios) != 2 {
				t.Fatalf("unexpected report for %v: %+v", order, report)
			}
			if report.Scenarios[0].ID != order[0] || report.Scenarios[1].ID != order[1] {
				t.Fatalf("ran [%s %s], want %v", report.Scenarios[0].ID, report.Scenarios[1].ID, order)
			}
			if env.verifyCalls != 2 {
				t.Fatalf("expected baseline verify before each scenario (2), got %d", env.verifyCalls)
			}
		})
	}
}

func TestHomeScenarioFailsOnVersionOrBreadcrumbMismatchOffline(t *testing.T) {
	t.Parallel()

	t.Run("wrong Jenkins version fails home assertion", func(t *testing.T) {
		t.Parallel()

		reg := defaultRegistry()
		runner := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    t.TempDir(),
			EvidenceRoot: t.TempDir(),
			Selection:    Selection{ScenarioIDs: []string{scenarioHomeAuthenticated}},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          &fakeEnvBackend{},
			SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
				// EnvInfo reports 2.541.2, but screen displays 2.479.3.
				return newInteractiveHomeFakeSession(cfg, runID, "2.479.3"), nil
			},
		})
		_, err := runner.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "connected Jenkins version") {
			t.Fatalf("expected Jenkins version mismatch failure, got %v", err)
		}
	})

	t.Run("missing home breadcrumb fails home assertion", func(t *testing.T) {
		t.Parallel()

		reg := defaultRegistry()
		runner := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    t.TempDir(),
			EvidenceRoot: t.TempDir(),
			Selection:    Selection{ScenarioIDs: []string{scenarioHomeAuthenticated}},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          &fakeEnvBackend{},
			SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newInteractiveHomeFakeSession(cfg, runID, "2.541.2")
				s.route = "DevTeam"
				s.render()
				return s, nil
			},
		})
		_, err := runner.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "footer breadcrumb") {
			t.Fatalf("expected footer breadcrumb mismatch failure, got %v", err)
		}
	})
}

func TestHomeAuthenticatedRejectsInheritedStateOffline(t *testing.T) {
	t.Parallel()

	t.Run("inherited non-default theme fails", func(t *testing.T) {
		t.Parallel()

		reg := defaultRegistry()
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    t.TempDir(),
			EvidenceRoot: t.TempDir(),
			Selection:    Selection{ScenarioIDs: []string{scenarioHomeAuthenticated}},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          &fakeEnvBackend{},
			SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newInteractiveHomeFakeSession(cfg, runID, "2.541.2")
				s.initialTheme = "Nord"
				return s, nil
			},
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "Nord") {
			t.Fatalf("expected inherited theme failure mentioning Nord, got %v", err)
		}
	})

	t.Run("inherited favorite row fails", func(t *testing.T) {
		t.Parallel()

		reg := defaultRegistry()
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    t.TempDir(),
			EvidenceRoot: t.TempDir(),
			Selection:    Selection{ScenarioIDs: []string{scenarioHomeAuthenticated}},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          &fakeEnvBackend{},
			SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newInteractiveHomeFakeSession(cfg, runID, "2.541.2")
				s.tableCounts = map[string]int{"favorites": 1}
				return s, nil
			},
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "favorites") {
			t.Fatalf("expected inherited favorites failure, got %v", err)
		}
	})

	t.Run("inherited run row fails", func(t *testing.T) {
		t.Parallel()

		reg := defaultRegistry()
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    t.TempDir(),
			EvidenceRoot: t.TempDir(),
			Selection:    Selection{ScenarioIDs: []string{scenarioHomeAuthenticated}},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          &fakeEnvBackend{},
			SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
				s := newInteractiveHomeFakeSession(cfg, runID, "2.541.2")
				s.tableCounts = map[string]int{"runs": 2}
				return s, nil
			},
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "runs") {
			t.Fatalf("expected inherited runs failure, got %v", err)
		}
	})
}

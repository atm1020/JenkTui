package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

// interactiveHomeFakeSession simulates the home screen and theme selector dialog
// so both real scenario functions can be verified offline in either order.
type interactiveHomeFakeSession struct {
	*fakeDriverSession
	jenkinsVersion string
	route          string
	initialTheme   string
	tableCounts    map[string]int
	themeOpen      bool
	selectedTheme  string
	savedTheme     string
}

func newInteractiveHomeFakeSession(cfg driver.Config, runID, jenkinsVersion string) *interactiveHomeFakeSession {
	base := newFakeDriverSession(cfg, runID)
	s := &interactiveHomeFakeSession{
		fakeDriverSession: base,
		jenkinsVersion:    jenkinsVersion,
		route:             "home",
		selectedTheme:     "GitHub Dark",
		savedTheme:        "GitHub Dark",
	}
	s.render()
	return s
}

func (s *interactiveHomeFakeSession) render() {
	var b strings.Builder
	fmt.Fprintf(&b, "Server    %s\n", s.cfg.JenkinsURL)
	fmt.Fprintf(&b, "Jenkins   %s\n", s.jenkinsVersion)
	b.WriteString("JenkTui   dev\n")
	if s.themeOpen {
		b.WriteString("╭─ Select Theme ─ 11 themes ─╮\n")
		if s.savedTheme == "Gruvbox" {
			b.WriteString("│ ○ GitHub Dark              │\n")
			b.WriteString("│ ▸ ● Gruvbox       current  │\n")
		} else {
			b.WriteString("│ ▸ ● GitHub Dark   current  │\n")
			b.WriteString("│ ○ Gruvbox                  │\n")
		}
		b.WriteString("╰────────────────────────────╯\n")
	}
	fmt.Fprintf(&b, "%s · Local │ %s  ? help\n", s.cfg.User, s.route)
	s.screen = b.String()
}

func (s *interactiveHomeFakeSession) Up(ctx context.Context) (driver.UpResult, error) {
	res, err := s.fakeDriverSession.Up(ctx)
	if err != nil {
		return res, err
	}
	if s.initialTheme != "" {
		cfgPath := filepath.Join(s.home, ".config", "JenkTui", "config.json")
		data, _ := json.Marshal(map[string]any{"theme": s.initialTheme})
		if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
			return driver.UpResult{}, err
		}
	}
	s.loadThemeFromDisk()
	s.themeOpen = false
	s.render()
	return res, nil
}

func (s *interactiveHomeFakeSession) QueryDB(_ context.Context, query string) (string, error) {
	lower := strings.ToLower(query)
	for table, count := range s.tableCounts {
		if strings.Contains(lower, "from "+strings.ToLower(table)) {
			return fmt.Sprintf("cnt\n---\n%d\n", count), nil
		}
	}
	return "cnt\n---\n0\n", nil
}

func (s *interactiveHomeFakeSession) Restart(ctx context.Context) (driver.UpResult, error) {
	res, err := s.fakeDriverSession.Restart(ctx)
	if err != nil {
		return res, err
	}
	s.loadThemeFromDisk()
	s.themeOpen = false
	s.render()
	return res, nil
}

func (s *interactiveHomeFakeSession) loadThemeFromDisk() {
	raw, err := os.ReadFile(filepath.Join(s.home, ".config", "JenkTui", "config.json"))
	if err != nil {
		return
	}
	var cfg struct {
		Theme string `json:"theme"`
	}
	if err := json.Unmarshal(raw, &cfg); err == nil && cfg.Theme != "" {
		s.savedTheme = cfg.Theme
		s.selectedTheme = cfg.Theme
	}
}

func (s *interactiveHomeFakeSession) SendKeys(_ context.Context, keys ...string) error {
	for _, k := range keys {
		switch k {
		case "C-t":
			s.themeOpen = true
		case "j":
			if s.themeOpen {
				s.selectedTheme = "Gruvbox"
			}
		case "Enter":
			if s.themeOpen {
				s.savedTheme = s.selectedTheme
				s.themeOpen = false
				cfgPath := filepath.Join(s.home, ".config", "JenkTui", "config.json")
				data, _ := json.Marshal(map[string]any{"theme": s.savedTheme})
				if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
					return err
				}
			}
		case "C-c":
			if s.themeOpen {
				s.themeOpen = false
			}
		}
	}
	s.render()
	return nil
}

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

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

// interactiveNavFakeSession renders ANSI-styled frames matching JenkTui's home,
// Global Search, job, build, and log views so search-job-build-log can be
// verified offline including negative checks.
type interactiveNavFakeSession struct {
	*fakeDriverSession
	jenkinsVersion string
	fixtureBuild   int
	stages         []fixtureStage
	selectedStage  int
	route          string
	searchOpen     bool
	resultsFocused bool
	query          string
	snaps          []string
}

func newInteractiveNavFakeSession(cfg driver.Config, runID, jenkinsVersion string, fixtureBuild int) *interactiveNavFakeSession {
	base := newFakeDriverSession(cfg, runID)
	s := &interactiveNavFakeSession{
		fakeDriverSession: base,
		jenkinsVersion:    jenkinsVersion,
		fixtureBuild:      fixtureBuild,
		stages: []fixtureStage{
			{ID: "6", Name: "Checkout", Status: "SUCCESS"},
			{ID: "12", Name: "Dependencies", Status: "SUCCESS"},
			{ID: "18", Name: "Unit Tests", Status: "SUCCESS"},
		},
		route: "home",
	}
	s.render()
	return s
}

func (s *interactiveNavFakeSession) render() {
	const (
		bgSel = "\x1b[44m"
		reset = "\x1b[0m"
	)
	var b strings.Builder
	switch s.route {
	case "home":
		fmt.Fprintf(&b, "Server    %s\n", s.cfg.JenkinsURL)
		fmt.Fprintf(&b, "Jenkins   %s\n", s.jenkinsVersion)
		b.WriteString("JenkTui   dev\n")
	case "job":
		b.WriteString(fakeBoxLine("╭─ job ─ DevTeam  Frontend  mobile-app ", "─", "╮", 72))
		b.WriteString("│ Health Score: 100%                                                   │\n")
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [1] builds ", "─", "╮", 40))
		fmt.Fprintf(&b, "│%s▸ ● #%-3d  SUCCESS  1m 12s             %s│\n", bgSel, s.fixtureBuild, reset)
		b.WriteString(fakeBoxLine("╰", "─", "╯", 40))
	case "build":
		b.WriteString(fakeBoxLine(fmt.Sprintf("╭─ build ─ Build #%d ", s.fixtureBuild), "─", "╮", 72))
		b.WriteString("│ Status: SUCCESS  Started by: seed                                    │\n")
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [1] stages ", "─", "╮", 72))
		for i, st := range s.stages {
			if i == s.selectedStage {
				b.WriteString(fakeBoxContent(fmt.Sprintf("▸ ● %s", st.Name), 72, bgSel, reset))
			} else {
				b.WriteString(fakeBoxContent(fmt.Sprintf("  ● %s", st.Name), 72, "", ""))
			}
		}
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		active := s.stages[s.selectedStage]
		b.WriteString(fakeBoxLine("╭─ [2] steps ", "─", "╮", 72))
		b.WriteString(fakeBoxContent(fmt.Sprintf("Stage: %s  Stage ID: %s", active.Name, active.ID), 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
	}

	if s.searchOpen {
		inputText := s.query
		if inputText == "" {
			inputText = "Global Search..."
		}
		topBorder := "  ╭─ Global Search ──────────────────────────╮  \n"
		if s.query == navJobName {
			topBorder = "  ╭─ Global Search ───────────────── 1 item ─╮  \n"
		}
		b.WriteString(topBorder)
		fmt.Fprintf(&b, "  │ > %-38s │  \n", inputText)
		b.WriteString("  │ ──────────────────────────────────────── │  \n")
		if s.query == "" || strings.Contains(navJobName, s.query) {
			row := "  │ ⚙ mobile-app   DevTeam » Frontend        │  "
			if s.resultsFocused {
				row = fmt.Sprintf("  │ %s‣ ⚙ mobile-app   DevTeam » Frontend     %s │  ", bgSel, reset)
			}
			b.WriteString(row + "\n")
		} else {
			b.WriteString("  │ No matching jobs                         │  \n")
		}
		b.WriteString("  ╰──────────────────────────────────────────╯  \n")
	}

	switch s.route {
	case "home":
		b.WriteString("local  Local  home\n")
	case "job":
		b.WriteString("local  DevTeam  Frontend  mobile-app\n")
	case "build":
		fmt.Fprintf(&b, "local  DevTeam  Frontend  mobile-app  %d\n", s.fixtureBuild)
	}
	s.screen = b.String()
}

func (s *interactiveNavFakeSession) Jenkins(_ context.Context, path string) ([]byte, error) {
	if strings.Contains(path, "lastCompletedBuild") {
		return []byte(fmt.Sprintf(`{"lastCompletedBuild":{"number":%d,"result":"SUCCESS"}}`, s.fixtureBuild)), nil
	}
	if strings.Contains(path, "wfapi/describe") {
		return []byte(`{"id":"17","name":"#17","status":"SUCCESS","stages":[{"id":"6","name":"Checkout","status":"SUCCESS"},{"id":"12","name":"Dependencies","status":"SUCCESS"},{"id":"18","name":"Unit Tests","status":"SUCCESS"}]}`), nil
	}
	return nil, fmt.Errorf("unexpected Jenkins GET path: %s", path)
}

func (s *interactiveNavFakeSession) Snap(_ context.Context, name string) (driver.SnapResult, error) {
	s.snaps = append(s.snaps, name)
	return s.fakeDriverSession.Snap(context.Background(), name)
}

func (s *interactiveNavFakeSession) Type(_ context.Context, text string) error {
	if s.searchOpen && !s.resultsFocused {
		s.query += text
		s.render()
	}
	return nil
}

func (s *interactiveNavFakeSession) SendKeys(_ context.Context, keys ...string) error {
	for _, k := range keys {
		switch k {
		case "C-p":
			s.searchOpen = true
			s.resultsFocused = false
			s.query = ""
		case "C-r":
			if s.searchOpen {
				s.query = ""
				s.resultsFocused = false
			}
		case "Enter":
			if s.searchOpen {
				if !s.resultsFocused {
					s.resultsFocused = true
				} else {
					s.searchOpen = false
					s.resultsFocused = false
					s.route = "job"
				}
			} else if s.route == "job" {
				s.route = "build"
				s.selectedStage = 0
			}
		case "j":
			if !s.searchOpen && s.route == "build" && s.selectedStage+1 < len(s.stages) {
				s.selectedStage++
			}
		}
		s.render()
	}
	return nil
}

func fakeBoxLine(prefix, fill, suffix string, width int) string {
	n := width - len([]rune(prefix)) - len([]rune(suffix))
	if n < 0 {
		n = 0
	}
	return prefix + strings.Repeat(fill, n) + suffix + "\n"
}

func fakeBoxContent(text string, width int, styleStart, styleEnd string) string {
	pad := width - 2 - len([]rune(text))
	if pad < 0 {
		pad = 0
	}
	return fmt.Sprintf("│%s%s%s%s│\n", styleStart, text, strings.Repeat(" ", pad), styleEnd)
}

func TestSearchJobBuildLogRegisteredInSmoke(t *testing.T) {
	reg := NewRegistry()
	registerDefaultScenarios(reg)

	selected, err := reg.Select(Selection{Suite: DefaultSuiteName, SuiteSet: true})
	if err != nil {
		t.Fatalf("Select(smoke) failed: %v", err)
	}
	var ids []string
	for _, sc := range selected {
		ids = append(ids, sc.ID)
	}
	if !slices.Contains(ids, scenarioSearchJobBuildLog) {
		t.Fatalf("expected %q in smoke suite, got %v", scenarioSearchJobBuildLog, ids)
	}
}

func TestSearchJobBuildLogStepA(t *testing.T) {
	t.Parallel()
	const fixtureBuild = 17
	fake := newInteractiveNavFakeSession(driver.Config{
		JenkinsURL: "http://127.0.0.1:18080",
		User:       "local",
	}, "run-nav", "2.492.1", fixtureBuild)

	sc := &ScenarioContext{
		Scenario: Scenario{ID: scenarioSearchJobBuildLog, Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke},
		Env: EnvInfo{
			JenkinsURL:     "http://127.0.0.1:18080",
			JenkinsVersion: "2.492.1",
			User:           "local",
		},
		envBackend: &fakeEnvBackend{},
		sessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
			fake.cfg = cfg
			fake.render()
			return fake, nil
		},
	}

	if err := runSearchJobBuildLog(context.Background(), sc); err != nil {
		t.Fatalf("runSearchJobBuildLog failed: %v", err)
	}
	for _, wantSnap := range []string{"nav-01-home", "nav-02-search-results", "nav-03-job-page", "nav-04-build-page", "nav-05-build-stage-selected"} {
		if !slices.Contains(fake.snaps, wantSnap) {
			t.Fatalf("expected snap %q, got %v", wantSnap, fake.snaps)
		}
	}
}

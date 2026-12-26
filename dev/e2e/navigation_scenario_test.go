package main

import (
	"context"
	"errors"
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
	logSearchOpen  bool
	logSearchQuery string
	logLine        string
	visitedJob     bool
	query          string
	snaps          []string
}

func newInteractiveNavFakeSession(cfg driver.Config, runID, jenkinsVersion string, fixtureBuild int) *interactiveNavFakeSession {
	base := newFakeDriverSession(cfg, runID)
	s := &interactiveNavFakeSession{
		fakeDriverSession: base,
		jenkinsVersion:    jenkinsVersion,
		fixtureBuild:      fixtureBuild,
		logLine:           "Running unit tests...",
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
		bgBar = "\x1b[48;5;236m"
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
	case "log":
		b.WriteString(fakeBoxLine("╭─ [3] log ─ zoomed ", "─", "╮", 72))
		status := "Loaded: 1-42/42 | Line: 1 | Scroll: 2%"
		if s.logSearchQuery != "" && !s.logSearchOpen {
			status += " | Matches: 1/1"
		}
		b.WriteString(fakeBoxContent(status, 72, "", ""))
		b.WriteString(fakeBoxContent("12:00:01 "+s.logLine, 72, "", ""))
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

	footer := func(text string) string {
		pad := 72 - len([]rune(text))
		if pad < 0 {
			pad = 0
		}
		return bgBar + text + strings.Repeat(" ", pad) + reset + "\n"
	}
	switch s.route {
	case "home":
		if s.visitedJob {
			b.WriteString(footer("local · Local │ Home  ? help"))
		} else {
			b.WriteString(footer("local · Local │ home  ? help"))
		}
	case "job":
		b.WriteString(footer("local · Local │ DevTeam  Frontend  mobile-app  ? help"))
	case "build":
		b.WriteString(footer(fmt.Sprintf("local · Local │ DevTeam  Frontend  mobile-app  %d  ? help", s.fixtureBuild)))
	case "log":
		b.WriteString(footer("local · Local │ DevTeam  Frontend  mobile-app  console  ? help"))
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
	if strings.Contains(path, "consoleText") {
		return []byte("Started by user seed\nChecking out source...\n" + s.logLine + "\nFinished: SUCCESS\n"), nil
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
	} else if s.logSearchOpen {
		s.logSearchQuery += text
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
					s.visitedJob = true
				}
			} else if s.logSearchOpen {
				s.logSearchOpen = false
			} else if s.route == "job" {
				s.route = "build"
				s.selectedStage = 0
			}
		case "j":
			if !s.searchOpen && !s.logSearchOpen && s.route == "build" && s.selectedStage+1 < len(s.stages) {
				s.selectedStage++
			}
		case "L":
			if !s.searchOpen && s.route == "build" {
				s.route = "log"
			}
		case "/":
			if !s.searchOpen && s.route == "log" {
				s.logSearchOpen = true
				s.logSearchQuery = ""
			}
		case "z":
			if !s.searchOpen && s.route == "log" {
				s.logSearchOpen = false
				s.route = "build"
			}
		case "C-j":
			if !s.searchOpen && s.route == "build" {
				s.route = "job"
			}
		case "b":
			if !s.searchOpen && s.route == "job" {
				s.route = "home"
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

func TestSearchJobBuildLogFullJourney(t *testing.T) {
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
	for _, wantSnap := range []string{
		"nav-01-home",
		"nav-02-search-results",
		"nav-03-job-page",
		"nav-04-build-page",
		"nav-05-build-stage-selected",
		"nav-06-log-viewer",
		"nav-07-back-build",
		"nav-08-back-job",
		"nav-09-back-home",
	} {
		if !slices.Contains(fake.snaps, wantSnap) {
			t.Fatalf("expected snap %q, got %v", wantSnap, fake.snaps)
		}
	}
}

func TestSearchJobBuildLogNegativeChecks(t *testing.T) {
	t.Parallel()
	const bgSel = "\x1b[44m"
	const reset = "\x1b[0m"

	makeSess := func(screen string) *fakeDriverSession {
		s := newFakeDriverSession(driver.Config{JenkinsURL: "http://127.0.0.1:18080", User: "local"}, "run-neg")
		s.screen = screen
		return s
	}

	assertFails := func(t *testing.T, err error, desc string) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected %s to fail, got nil", desc)
		}
		var assertErr *driver.AssertError
		if !errors.As(err, &assertErr) {
			t.Fatalf("expected *driver.AssertError for %s, got %T: %v", desc, err, err)
		}
	}

	t.Run("different build number fails job selection check", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ [1] builds ", "─", "╮", 40))
		b.WriteString(fakeBoxContent("▸ ● #16  SUCCESS  1m 12s", 40, bgSel, reset))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 40))
		b.WriteString("local  DevTeam  Frontend  mobile-app\n")
		assertFails(t, assertJobBuildSelectedNow(context.Background(), makeSess(b.String()), 17), "wrong build #16")
	})

	t.Run("loading spinner placeholder fails build loaded check", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ build ─ Build #17 ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Loading build...", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString("local  DevTeam  Frontend  mobile-app  17\n")
		assertFails(t, assertBuildLoadedNow(context.Background(), makeSess(b.String()), 17), "loading build spinner")
	})

	t.Run("stage only in steps pane fails stages pane selection check", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ [1] stages ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("▸ ● Checkout", 72, bgSel, reset))
		b.WriteString(fakeBoxContent("  ● Dependencies", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [2] steps ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Stage: Dependencies  Stage ID: 12", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString("local  DevTeam  Frontend  mobile-app  17\n")
		assertFails(t, assertStageInPaneNow(context.Background(), makeSess(b.String()), "Dependencies"), "stage only in [2] steps")
	})

	t.Run("stale build background fails back-to-job destination check", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ build ─ Build #17 ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Status: SUCCESS", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [1] builds ", "─", "╮", 40))
		b.WriteString(fakeBoxContent("▸ ● #17  SUCCESS  1m 12s", 40, bgSel, reset))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 40))
		footer := "local · Local │ DevTeam  Frontend  mobile-app  ? help"
		b.WriteString("\x1b[48;5;236m" + footer + strings.Repeat(" ", 72-len([]rune(footer))) + "\x1b[0m\n")
		err := assertJobDestinationActiveNow(context.Background(), makeSess(b.String()), 17)
		assertFails(t, err, "stale Build #17 header")
		if !strings.Contains(err.Error(), "Build #17") {
			t.Fatalf("expected error to mention stale Build #17, got: %v", err)
		}
	})
}

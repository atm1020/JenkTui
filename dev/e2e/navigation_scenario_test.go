package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	"github.com/charmbracelet/x/ansi"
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
	logZoomed      bool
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
		title := fmt.Sprintf("╭─ [3] log ─ Full Console (#%d) ", s.fixtureBuild)
		if s.logZoomed {
			title += "────────────────── zoomed "
		} else {
			b.WriteString(fakeBoxLine("╭─ [1] stages ", "─", "╮", 72))
			b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		}
		b.WriteString(fakeBoxLine(title, "─", "╮", 72))
		status := "Loaded: 1-42/42 | Line: 1 | Scroll: 2%"
		if s.logSearchOpen {
			b.WriteString(fakeBoxContent("/ Search in logs...", 72, "", ""))
		}
		gutter := "  1 │ "
		if s.logSearchQuery != "" && !s.logSearchOpen {
			status = "Matches: 1/1 | " + status
			gutter = "  1 │›"
		}
		b.WriteString(fakeBoxContent(status, 72, "", ""))
		b.WriteString(fakeBoxContent(gutter+s.logLine, 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
	}

	if s.searchOpen {
		inputText := s.query
		if inputText == "" {
			inputText = "Global Search..."
		}
		const width = 46
		suffix := "╮"
		if s.resultsFocused && s.query == navJobName {
			suffix = " 1 item ─╮"
		}
		b.WriteString("  " + fakeBoxLine("╭─ Global Search ", "─", suffix, width))
		b.WriteString("  " + fakeBoxContent(" > "+inputText, width, "", ""))
		b.WriteString("  " + fakeBoxContent(strings.Repeat("─", width-2), width, "", ""))
		if s.resultsFocused && s.query == navJobName {
			b.WriteString("  " + fakeBoxContent(" ▸ ‣  mobile-app", width, bgSel, reset))
			b.WriteString("  " + fakeBoxContent("      DevTeam » Frontend", width, "", ""))
		} else {
			b.WriteString("  " + fakeBoxContent(" Type a query and press Enter", width, "", ""))
		}
		b.WriteString("  " + fakeBoxLine("╰", "─", "╯", width))
	}

	footer := func(text string) string {
		pad := max(0, 72-len([]rune(text)))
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
		b.WriteString(footer("local · Local │ DevTeam  Frontend  mobile-app │ ? help"))
	case "build":
		b.WriteString(footer(fmt.Sprintf("local · Local │ DevTeam  Frontend  mobile-app  %d │ ? help", s.fixtureBuild)))
	case "log":
		b.WriteString(footer(fmt.Sprintf("local · Local │ DevTeam  Frontend  mobile-app  %d  console │ ? help", s.fixtureBuild)))
	}
	s.screen = b.String()
}

func (s *interactiveNavFakeSession) WaitCrumb(_ context.Context, re *regexp.Regexp, _ time.Duration) (string, error) {
	screen := ansi.Strip(s.screen)
	if !re.MatchString(driver.FooterRow(screen)) {
		return "", driver.ErrTimeout
	}
	return screen, nil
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
				s.logZoomed = !s.logZoomed
			}
		case "1":
			if !s.searchOpen && s.route == "log" && !s.logZoomed {
				s.route = "build"
			}
		case "b":
			if !s.searchOpen {
				switch s.route {
				case "build":
					s.route = "job"
				case "job":
					s.route = "home"
				}
			}
		}
		s.render()
	}
	return nil
}

func fakeBoxLine(prefix, fill, suffix string, width int) string {
	n := max(0, width-len([]rune(prefix))-len([]rune(suffix)))
	return prefix + strings.Repeat(fill, n) + suffix + "\n"
}

func fakeBoxContent(text string, width int, styleStart, styleEnd string) string {
	pad := max(0, width-2-len([]rune(text)))
	return fmt.Sprintf("│%s%s%s%s│\n", styleStart, text, strings.Repeat(" ", pad), styleEnd)
}

func TestSearchJobBuildLogRegisteredInSmoke(t *testing.T) {
	reg := defaultRegistry()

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
	var fake *interactiveNavFakeSession
	sc := &ScenarioContext{
		Scenario: Scenario{ID: scenarioSearchJobBuildLog, Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke},
		Env: EnvInfo{
			JenkinsURL:     "http://127.0.0.1:18080",
			JenkinsVersion: "2.492.1",
			User:           "local",
		},
		runID:      "run-nav",
		stateRoot:  t.TempDir(),
		evidRoot:   t.TempDir(),
		envBackend: &fakeEnvBackend{},
		sessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
			fake = newInteractiveNavFakeSession(cfg, runID, "2.492.1", 17)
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
		t.Parallel()
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ [1] builds ", "─", "╮", 40))
		b.WriteString(fakeBoxContent("▸ ● #16  SUCCESS  1m 12s", 40, bgSel, reset))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 40))
		b.WriteString("local  DevTeam  Frontend  mobile-app\n")
		_, err := makeSess(b.String()).AssertNow(context.Background(), jobSelectionCheck(17))
		assertFails(t, err, "wrong build #16")
	})

	t.Run("loading spinner placeholder fails build loaded check", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ build ─ Build #17 ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Loading build...", 72, "", ""))
		b.WriteString(fakeBoxContent("Stage ID: 12", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString("local  DevTeam  Frontend  mobile-app  17\n")
		_, err := makeSess(b.String()).AssertNow(context.Background(), buildLoadedCheck(17))
		assertFails(t, err, "loading build spinner")
		if !strings.Contains(err.Error(), "Loading build...") {
			t.Fatalf("expected the spinner to fail the check, got: %v", err)
		}
	})

	t.Run("stage only in steps pane fails stages pane selection check", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ [1] stages ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("▸ ● Checkout", 72, bgSel, reset))
		b.WriteString(fakeBoxContent("  ● Dependencies", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [2] steps ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("▸ ● Dependencies", 72, bgSel, reset))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString("local  DevTeam  Frontend  mobile-app  17\n")
		_, err := makeSess(b.String()).AssertNow(context.Background(), driver.CheckSpec{
			Region:  driver.PaneRegionRegex(navStagesRe),
			Clauses: []driver.Clause{selectedStage("Dependencies")},
		})
		assertFails(t, err, "stage only in [2] steps")
	})

	t.Run("reject invalid full console frames", func(t *testing.T) {
		t.Parallel()
		const (
			console = "[3] log ─ Full Console (#17)"
			loaded  = "Loaded: 1-42/42 | Line: 1 | Scroll: 2%"
		)
		pane := func(title string, rows ...string) string {
			var b strings.Builder
			b.WriteString(fakeBoxLine("╭─ "+title+" ", "─", "╮", 72))
			for _, row := range rows {
				b.WriteString(fakeBoxContent(row, 72, "", ""))
			}
			b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
			return b.String()
		}
		spec := logLoadedCheck(17)
		if _, err := makeSess(pane(console, loaded)).AssertNow(context.Background(), spec); err != nil {
			t.Fatalf("expected settled full console to pass: %v", err)
		}
		covered := pane(console, loaded,
			"       "+strings.TrimSuffix(fakeBoxLine("╭─ Global Search ", "─", "╮", 38), "\n"),
			"       "+strings.TrimSuffix(fakeBoxContent("Search...", 38, "", ""), "\n"),
			"       "+strings.TrimSuffix(fakeBoxLine("╰", "─", "╯", 38), "\n"),
		)
		for _, tc := range []struct{ name, frame, diagnostic string }{
			{"wrong build", pane("[3] log ─ Full Console (#16)", loaded), `note="Full Console (#16)"`},
			{"wrong scope", pane("[3] log ─ Stage: Dependencies", loaded), `note="Stage: Dependencies"`},
			{"stale background under a dialog", covered, "partly covered by"},
			{"loading text", pane(console, loaded, "Loading console..."), "Loading console..."},
			{"search spinner", pane(console, "⣽ Matches: 1/1 | "+loaded), "⣽"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := makeSess(tc.frame).AssertNow(context.Background(), spec)
				assertFails(t, err, tc.name)
				if !strings.Contains(err.Error(), tc.diagnostic) {
					t.Fatalf("expected error to mention %q, got: %v", tc.diagnostic, err)
				}
			})
		}
	})

	t.Run("visible match without cursor fails log search check", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ [3] log ─ Full Console (#17) ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Matches: 1/1 | Loaded: 1-42/42 | Line: 17 | Scroll: 40%", 72, "", ""))
		b.WriteString(fakeBoxContent("  17 │›[Pipeline] sh", 72, "", ""))
		b.WriteString(fakeBoxContent("  33 │ "+navKnownLogText, 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))

		sess := makeSess(b.String())
		if _, err := sess.AssertNow(context.Background(), logLoadedCheck(17)); err != nil {
			t.Fatalf("expected the settled frame to pass the log readiness check: %v", err)
		}
		_, err := sess.AssertNow(context.Background(), logCursorCheck(17, navKnownLogText))
		assertFails(t, err, "match on a different row from the cursor")
	})

	t.Run("stale build background fails back-to-job destination check", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString(fakeBoxLine("╭─ build ─ Build #17 ", "─", "╮", 72))
		b.WriteString(fakeBoxContent("Status: SUCCESS", 72, "", ""))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 72))
		b.WriteString(fakeBoxLine("╭─ [1] builds ", "─", "╮", 40))
		b.WriteString(fakeBoxContent("▸ ● #17  SUCCESS  1m 12s", 40, bgSel, reset))
		b.WriteString(fakeBoxLine("╰", "─", "╯", 40))
		footer := "local · Local │ DevTeam  Frontend  mobile-app │ ? help"
		b.WriteString("\x1b[48;5;236m" + footer + strings.Repeat(" ", 72-len([]rune(footer))) + "\x1b[0m\n")
		sess := makeSess(b.String())
		if !navJobCrumbRe.MatchString(footer) {
			t.Fatal("expected the job breadcrumb to match")
		}
		if _, err := sess.AssertNow(context.Background(), jobSelectionCheck(17)); err != nil {
			t.Fatalf("expected the stale frame to also have the selected job build: %v", err)
		}
		_, err := sess.AssertNow(context.Background(), backJobScreenCheck())
		assertFails(t, err, "stale Build #17 header")
		if !strings.Contains(err.Error(), "Build #17") {
			t.Fatalf("expected error to mention stale Build #17, got: %v", err)
		}
	})
}

func TestSelectedStageMatching(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		stage     string
		tree      bool
		row       string
		wantMatch bool
	}{
		{
			name:      "ci failure bundle row with bar at column 0",
			stage:     "Install",
			row:       "▸ \uebb3 Install                         ▄▄▄▄▄▄▄▄▄▄▄▄   │               │              │             │         2s",
			wantMatch: true,
		},
		{
			name:      "row with 0s grid line before bar",
			stage:     "Install",
			row:       "▸ \uebb3 Install                         │ ▄▄▄▄▄▄▄▄▄▄▄▄   │               │              │             │         2s",
			wantMatch: true,
		},
		{
			name:      "group wrapper bar at column 0",
			stage:     "Parallel Tests",
			row:       "▸ \uebb3 Parallel Tests                  ───────────────│               │              │             │         6s",
			wantMatch: true,
		},
		{
			name:      "running group wrapper bar at column 0",
			stage:     "Parallel Tests",
			row:       "▸ \uebb3 Parallel Tests                  ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌│               │              │             │         6s",
			wantMatch: true,
		},
		{
			name:      "aborted or queued bar at column 0",
			stage:     "Deploy",
			row:       "▸ \uebb3 Deploy                          ┄┄┄┄┄┄┄┄┄      │               │              │             │         1s",
			wantMatch: true,
		},
		{
			name:      "running pulse bar at column 0",
			stage:     "Build",
			row:       "▸ \uebb3 Build                           ▂▃▄▅▄▃▂        │               │              │             │         3s",
			wantMatch: true,
		},
		{
			name:      "row ending with stage name",
			stage:     "Checkout",
			row:       "▸ ● Checkout",
			wantMatch: true,
		},
		{
			name:      "row without icon",
			stage:     "Install",
			row:       "▸ Install   │",
			wantMatch: true,
		},
		{
			name:      "row followed directly by duration",
			stage:     "Install",
			row:       "▸ ● Install   2s",
			wantMatch: true,
		},
		{
			name:      "timeline tree child row",
			stage:     "Unit",
			tree:      true,
			row:       "▸ ├─ \uebb3 Unit                         │          ▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄            │             │         4s",
			wantMatch: true,
		},
		{
			name:      "timeline tree last child with bar at column 0",
			stage:     "Integration",
			tree:      true,
			row:       "▸ └─ \uebb3 Integration                  ▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄│               │              │             │         5s",
			wantMatch: true,
		},
		{
			name:      "tree child rejected without allowTreePrefix",
			stage:     "Unit",
			tree:      false,
			row:       "▸ ├─ \uebb3 Unit                         │          ▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄            │             │         4s",
			wantMatch: false,
		},
		{
			name:      "different selected stage",
			stage:     "Install",
			row:       "▸ \uebb3 Parallel Tests                  │          ───────────────────────────────────│             │         6s",
			wantMatch: false,
		},
		{
			name:      "unselected row",
			stage:     "Install",
			row:       "  \uebb3 Install                         ▄▄▄▄▄▄▄▄▄▄▄▄   │               │              │             │         2s",
			wantMatch: false,
		},
		{
			name:      "prefix of another stage name",
			stage:     "Install",
			row:       "▸ \uebb3 Install deps                    ▄▄▄▄▄▄▄▄▄▄▄▄   │               │              │             │         2s",
			wantMatch: false,
		},
		{
			name:      "prefix of hyphenated stage name",
			stage:     "Install",
			row:       "▸ \uebb3 Install-deps                    │",
			wantMatch: false,
		},
		{
			name:      "prefix followed by bare number without duration unit",
			stage:     "Install",
			row:       "▸ \uebb3 Install 2                       │",
			wantMatch: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			re := selectedStageRegex(tc.stage, tc.tree)
			if got := re.MatchString(tc.row); got != tc.wantMatch {
				t.Fatalf("selectedStageRegex(%q, %v) = %q: match(%q) = %v, want %v", tc.stage, tc.tree, re.String(), tc.row, got, tc.wantMatch)
			}
		})
	}
}

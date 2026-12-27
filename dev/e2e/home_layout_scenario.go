package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioHomeLayout120x35    = "home-layout-120x35"
	scenarioHomeLayout80x24     = "home-layout-80x24"
	scenarioHomeLayout48x20     = "home-layout-48x20"
	scenarioHomeLayout20x20     = "home-layout-20x20"
	scenarioTerminalMinSizeBdry = "terminal-min-size-boundaries"

	minTerminalWidth  = 80
	minTerminalHeight = 24
)

type homeLayoutSpec struct {
	id          string
	cols        int
	rows        int
	wantLocal   bool
	wantFullHlp bool
	wantGuard   bool
}

var (
	homeLayoutSpecs = []homeLayoutSpec{
		{id: scenarioHomeLayout120x35, cols: 120, rows: 35, wantLocal: true, wantFullHlp: true},
		{id: scenarioHomeLayout80x24, cols: 80, rows: 24, wantLocal: true, wantFullHlp: true},
		{id: scenarioHomeLayout48x20, cols: 48, rows: 20, wantGuard: true},
		{id: scenarioHomeLayout20x20, cols: 20, rows: 20, wantGuard: true},
	}

	sgrSeqPattern = regexp.MustCompile("\x1b\\[([0-9;:]*)m")
)

func registerHomeLayoutScenarios(reg *Registry) error {
	for _, spec := range homeLayoutSpecs {
		s := spec
		var routes []string
		desc := fmt.Sprintf("Home splash and footer rendering at %dx%d with transparent surface", s.cols, s.rows)
		if s.wantGuard {
			routes = []string{"home-theme-help/min-terminal-size"}
			desc = fmt.Sprintf("Minimum terminal size guard at %dx%d hides chrome and reports required 80x24 size", s.cols, s.rows)
		} else {
			routes = []string{"home-theme-help/start-single-server"}
		}
		if err := reg.Register(Scenario{
			ID:          s.id,
			Routes:      routes,
			Suite:       "full",
			SeedProfile: SeedProfileSmoke,
			Description: desc,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				return runHomeLayout(ctx, sc, s)
			},
		}); err != nil {
			return err
		}
	}
	return reg.Register(Scenario{
		ID:          scenarioTerminalMinSizeBdry,
		Routes:      []string{"home-theme-help/min-terminal-size"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Terminal size boundary checks: 80x24 usable, 79x24 and 80x23 show resize guard, resize back recovers",
		Run:         runTerminalMinSizeBoundaries,
	})
}

func runHomeLayout(ctx context.Context, sc *ScenarioContext, spec homeLayoutSpec) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithTerminalSize(spec.cols, spec.rows))
	if err != nil {
		return err
	}
	if spec.wantGuard {
		if up.State != "terminal-too-small" {
			return fmt.Errorf("expected initial state %q at %dx%d, got %q", "terminal-too-small", spec.cols, spec.rows, up.State)
		}
		if err := assertMinSizeGuardScreen(ctx, sc.Session(), spec.cols, spec.rows); err != nil {
			return err
		}
		return snap(ctx, sc.Session(), fmt.Sprintf("home-%dx%d", spec.cols, spec.rows))
	}

	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}

	if err := assertHomeSplashFields(ctx, sc, user, spec); err != nil {
		return err
	}

	if err := assertSurfaceBGLineCount(ctx, sc.Session(), 0, "home above footer"); err != nil {
		return err
	}
	return snap(ctx, sc.Session(), fmt.Sprintf("home-%dx%d", spec.cols, spec.rows))
}

func runTerminalMinSizeBoundaries(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithTerminalSize(minTerminalWidth, minTerminalHeight))
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q at 80x24, got %q", "home", up.State)
	}
	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}
	boundarySpec := homeLayoutSpec{cols: minTerminalWidth, rows: minTerminalHeight, wantLocal: true, wantFullHlp: true}
	if err := assertHomeSplashFields(ctx, sc, user, boundarySpec); err != nil {
		return err
	}
	if err := snap(ctx, sc.Session(), "boundary-80x24-initial"); err != nil {
		return err
	}

	// One column short -> guard.
	if err := sc.Session().Resize(ctx, minTerminalWidth-1, minTerminalHeight); err != nil {
		return fmt.Errorf("resizing to 79x24: %w", err)
	}
	if err := assertMinSizeGuardScreen(ctx, sc.Session(), minTerminalWidth-1, minTerminalHeight); err != nil {
		return err
	}
	if err := snap(ctx, sc.Session(), "boundary-79x24-guard"); err != nil {
		return err
	}

	// One row short -> guard.
	if err := sc.Session().Resize(ctx, minTerminalWidth, minTerminalHeight-1); err != nil {
		return fmt.Errorf("resizing to 80x23: %w", err)
	}
	if err := assertMinSizeGuardScreen(ctx, sc.Session(), minTerminalWidth, minTerminalHeight-1); err != nil {
		return err
	}
	if err := snap(ctx, sc.Session(), "boundary-80x23-guard"); err != nil {
		return err
	}

	// Grow back to 80x24 -> home recovers intact.
	if err := sc.Session().Resize(ctx, minTerminalWidth, minTerminalHeight); err != nil {
		return fmt.Errorf("resizing back to 80x24: %w", err)
	}
	if err := assertHomeSplashFields(ctx, sc, user, boundarySpec); err != nil {
		return fmt.Errorf("home did not recover after resize back to 80x24: %w", err)
	}
	if err := assertSurfaceBGLineCount(ctx, sc.Session(), 0, "home above footer after recovery"); err != nil {
		return err
	}
	return snap(ctx, sc.Session(), "boundary-80x24-recovered")
}

func assertMinSizeGuardScreen(ctx context.Context, sess DriverSession, cols, rows int) error {
	want := fmt.Sprintf("Terminal too small: need at least %dx%d, have %dx%d. Resize to continue.",
		minTerminalWidth, minTerminalHeight, cols, rows)
	deadline := time.Now().Add(driver.DefaultWaitTimeout)
	var last string
	for {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return fmt.Errorf("capturing screen for %dx%d guard: %w", cols, rows, err)
		}
		last = screen
		normalized := strings.Join(strings.Fields(screen), " ")
		if strings.Contains(normalized, want) {
			if strings.Contains(screen, "Server") || strings.Contains(screen, "? help") {
				return fmt.Errorf("%dx%d guard screen leaked app chrome:\n%s", cols, rows, screen)
			}
			raw, err := sess.ScreenANSI(ctx)
			if err != nil {
				return fmt.Errorf("capturing ANSI for %dx%d guard: %w", cols, rows, err)
			}
			if got := countAllBackgroundLines(raw); got != 0 {
				return fmt.Errorf("%dx%d guard screen: expected 0 line(s) with SGR 48 background escape, got %d", cols, rows, got)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for guard message %q on %dx%d screen; last screen:\n%s", want, cols, rows, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func countAllBackgroundLines(ansiScreen string) int {
	trimmed := strings.TrimRight(ansiScreen, "\n")
	if trimmed == "" {
		return 0
	}
	count := 0
	for _, line := range strings.Split(trimmed, "\n") {
		if lineHasSGRBackground(line) {
			count++
		}
	}
	return count
}

func assertHomeSplashFields(ctx context.Context, sc *ScenarioContext, user string, spec homeLayoutSpec) error {
	serverRe := regexp.MustCompile(`Server\s+` + regexp.QuoteMeta(sc.Env.JenkinsURL))
	if _, err := sc.Session().Wait(ctx, serverRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home %dx%d missing server URL %q: %w", spec.cols, spec.rows, sc.Env.JenkinsURL, err)
	}
	versionRe := regexp.MustCompile(`Jenkins\s+` + regexp.QuoteMeta(sc.Env.JenkinsVersion))
	if _, err := sc.Session().Wait(ctx, versionRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home %dx%d missing Jenkins version %q: %w", spec.cols, spec.rows, sc.Env.JenkinsVersion, err)
	}
	if _, err := sc.Session().Wait(ctx, regexp.MustCompile(`JenkTui\s+\S+`), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home %dx%d missing JenkTui version line: %w", spec.cols, spec.rows, err)
	}

	var clauses []driver.Clause
	clauses = append(clauses, driver.Present(user), driver.Present("home"))
	if spec.wantLocal {
		clauses = append(clauses, driver.Present("Local"))
	} else {
		clauses = append(clauses, driver.Absent("Local"))
	}
	if spec.wantFullHlp {
		clauses = append(clauses, driver.Present("? help"))
	}
	specCheck := driver.CheckSpec{
		Region:  driver.FooterRegion(),
		Clauses: clauses,
	}
	if _, err := sc.Session().WaitAssert(ctx, specCheck, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home %dx%d footer check failed: %w", spec.cols, spec.rows, err)
	}
	return nil
}

// assertSurfaceBGLineCount checks that exactly want non-footer lines contain
// SGR 48 background escapes (truecolor/256-color background paint).
func assertSurfaceBGLineCount(ctx context.Context, sess DriverSession, want int, label string) error {
	raw, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing ANSI for %s: %w", label, err)
	}
	got := countBackgroundLinesAboveFooter(raw)
	if got != want {
		return fmt.Errorf("%s: expected %d line(s) with background escape above footer, got %d", label, want, got)
	}
	return nil
}

func countBackgroundLinesAboveFooter(ansiScreen string) int {
	trimmed := strings.TrimRight(ansiScreen, "\n")
	if trimmed == "" {
		return 0
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) <= 1 {
		return 0
	}
	above := lines[:len(lines)-1]
	count := 0
	for _, line := range above {
		if lineHasSGRBackground(line) {
			count++
		}
	}
	return count
}

// lineHasSGRBackground reports whether line contains an SGR 48 (extended
// background color) parameter inside an ANSI CSI ...m escape sequence.
// Extended foreground (38) and underline (58) parameter lists are skipped so
// RGB/256-color values equal to 48 (e.g. 38;2;10;48;200) are not misclassified.
func lineHasSGRBackground(line string) bool {
	for _, match := range sgrSeqPattern.FindAllStringSubmatch(line, -1) {
		if sgrParamsHaveBackground(match[1]) {
			return true
		}
	}
	return false
}

func sgrParamsHaveBackground(paramStr string) bool {
	if paramStr == "" {
		return false
	}
	awaitMode := false
	skip := 0
	for p := range strings.SplitSeq(paramStr, ";") {
		if skip > 0 {
			skip--
			continue
		}
		if awaitMode {
			awaitMode = false
			switch p {
			case "5":
				skip = 1
			case "2":
				skip = 3
			}
			continue
		}
		base, _, hasSub := strings.Cut(p, ":")
		switch base {
		case "48":
			return true
		case "38", "58":
			if !hasSub {
				awaitMode = true
			}
		}
	}
	return false
}

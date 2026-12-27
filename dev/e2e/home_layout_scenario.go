package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioHomeLayout120x35 = "home-layout-120x35"
	scenarioHomeLayout80x24  = "home-layout-80x24"
	scenarioHomeLayout48x20  = "home-layout-48x20"
	scenarioHomeLayout20x20  = "home-layout-20x20"
)

type homeLayoutSpec struct {
	id          string
	cols        int
	rows        int
	wantLocal   bool
	wantFullHlp bool
}

var homeLayoutSpecs = []homeLayoutSpec{
	{id: scenarioHomeLayout120x35, cols: 120, rows: 35, wantLocal: true, wantFullHlp: true},
	{id: scenarioHomeLayout80x24, cols: 80, rows: 24, wantLocal: true, wantFullHlp: true},
	{id: scenarioHomeLayout48x20, cols: 48, rows: 20, wantLocal: true, wantFullHlp: true},
	{id: scenarioHomeLayout20x20, cols: 20, rows: 20, wantLocal: false, wantFullHlp: false},
}

func registerHomeLayoutScenarios(reg *Registry) error {
	for _, spec := range homeLayoutSpecs {
		s := spec
		var routes []string
		desc := fmt.Sprintf("Home splash and footer rendering at %dx%d with transparent surface", s.cols, s.rows)
		if s.cols <= 48 {
			routes = []string{"home-theme-help/narrow-footer"}
			desc = fmt.Sprintf("Home footer degradation at narrow %dx%d terminal without losing route or wrapping", s.cols, s.rows)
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
	return nil
}

func runHomeLayout(ctx context.Context, sc *ScenarioContext, spec homeLayoutSpec) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx, WithTerminalSize(spec.cols, spec.rows))
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}

	if spec.cols >= 48 {
		if err := assertHomeSplashFields(ctx, sc, user, spec); err != nil {
			return err
		}
	} else {
		if err := assertHomeUltraNarrowFooter(ctx, sc); err != nil {
			return err
		}
	}

	if err := assertSurfaceBGLineCount(ctx, sc.Session(), 0, "home above footer"); err != nil {
		return err
	}
	if err := snap(ctx, sc.Session(), fmt.Sprintf("home-%dx%d", spec.cols, spec.rows)); err != nil {
		return err
	}
	return nil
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

func assertHomeUltraNarrowFooter(ctx context.Context, sc *ScenarioContext) error {
	specCheck := driver.CheckSpec{
		Region: driver.FooterRegion(),
		Clauses: []driver.Clause{
			driver.Present("home"),
			driver.Present("?"),
			driver.Absent("? help"),
			driver.Absent("Local"),
		},
	}
	if _, err := sc.Session().WaitAssert(ctx, specCheck, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("home 20x20 footer degradation check failed: %w", err)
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
	for i := 0; i < len(line); {
		esc := strings.Index(line[i:], "\x1b[")
		if esc < 0 {
			return false
		}
		start := i + esc + 2
		end := start
		for end < len(line) {
			b := line[end]
			if (b >= '0' && b <= '9') || b == ';' || b == ':' {
				end++
				continue
			}
			break
		}
		if end >= len(line) {
			return false
		}
		if line[end] == 'm' && sgrParamsHaveBackground(line[start:end]) {
			return true
		}
		i = end + 1
	}
	return false
}

func sgrParamsHaveBackground(paramStr string) bool {
	if paramStr == "" {
		return false
	}
	params := strings.Split(paramStr, ";")
	for i := 0; i < len(params); i++ {
		p := params[i]
		base := p
		hasSub := false
		if colon := strings.IndexByte(p, ':'); colon >= 0 {
			base = p[:colon]
			hasSub = true
		}
		switch base {
		case "48":
			return true
		case "38", "58":
			if hasSub || i+1 >= len(params) {
				continue
			}
			switch params[i+1] {
			case "5":
				i += 2
			case "2":
				i += 4
			}
		}
	}
	return false
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioLogHeavyNavSearchWrap = "log-heavy-nav-search-wrap"
	logHeavyJobName               = "log-heavy-job"
	logHeavyJobParent             = "DevTeam » Backend"
	logHeavyJobURLPath            = "/job/DevTeam/job/Backend/job/log-heavy-job"
	logHeavySearchQuery           = "Processing batch"
)

var (
	logHeavyJobCrumbRe = regexp.MustCompile(`│\s+` + regexp.QuoteMeta("DevTeam  Backend  log-heavy-job") + `\s+(?:│\s+)?\? help\s*$`)
	logHeavyConsoleRe  = regexp.MustCompile(`log-heavy-job.*console`)
	logScrollBottomRe  = regexp.MustCompile(`Scroll:\s*100%`)
	logScrollTopRe     = regexp.MustCompile(`Line:\s*1\s*\|.*Scroll:\s*0%`)
	logLineNumberRe    = regexp.MustCompile(`Line:\s*([0-9]+)`)
	logWrapOffHintRe   = regexp.MustCompile(`\[w\]\s*□\s*wrap`)
	logWrapOnHintRe    = regexp.MustCompile(`\[w\]\s*■\s*wrap`)
	logLoadedTailFmt   = `Loaded:\s*[0-9]+-%d/%d\b`
	logCursorSearchRe  = regexp.MustCompile(`^\s*[1-9][0-9]*\s*│›.*` + regexp.QuoteMeta(logHeavySearchQuery))
)

func matchCounterRe(n, total int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`Matches:\s*%d/%d\b`, n, total))
}

func registerLogNavScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioLogHeavyNavSearchWrap,
		Routes: []string{
			"log-viewer/scroll",
			"log-viewer/search",
			"log-viewer/search-next-prev",
			"log-viewer/wrap",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Heavy 1500+ line console log: verify total against Jenkins consoleText, chunked G/gg/{/} navigation, 1/500 search and n/p movement, and wrap toggle",
		Run:         runLogHeavyNavSearchWrap,
	})
}

func runLogHeavyNavSearchWrap(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	up, err := sc.Start(ctx)
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}

	sess := sc.Session()
	buildInfo, err := fetchFixtureBuild(ctx, sess, logHeavyJobURLPath)
	if err != nil {
		return err
	}
	consoleRaw, err := sess.Jenkins(ctx, fmt.Sprintf("%s/%d/consoleText", logHeavyJobURLPath, buildInfo.Number))
	if err != nil {
		return fmt.Errorf("fetching consoleText for %s #%d: %w", logHeavyJobURLPath, buildInfo.Number, err)
	}
	consoleText := string(consoleRaw)
	jenkinsLines := countLogicalLines(consoleText)
	if jenkinsLines < 1500 {
		return fmt.Errorf("expected %s #%d to have >= 1500 lines, got %d", logHeavyJobURLPath, buildInfo.Number, jenkinsLines)
	}
	expectedMatches := strings.Count(strings.ToLower(consoleText), strings.ToLower(logHeavySearchQuery))
	if expectedMatches < 4 {
		return fmt.Errorf("expected at least 4 %q matches in %s #%d consoleText, got %d", logHeavySearchQuery, logHeavyJobURLPath, buildInfo.Number, expectedMatches)
	}
	stageName, err := fetchFirstFixtureStage(ctx, sess, logHeavyJobURLPath, buildInfo.Number)
	if err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("Jenkins %s #%d consoleText lines=%d matches=%d firstStage=%q", logHeavyJobURLPath, buildInfo.Number, jenkinsLines, expectedMatches, stageName)); err != nil {
		return err
	}

	if err := openExactJobViaGlobalSearch(ctx, sess, logHeavyJobName, logHeavyJobParent, logHeavyJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("opening zoomed log for %s: %w", logHeavyJobName, err)
	}
	if _, err := sess.WaitCrumb(ctx, logHeavyConsoleRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s console breadcrumb: %w", logHeavyJobName, err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)
	if err := mustWait(ctx, sess, "waiting for heavy console log to load",
		logPane,
		driver.Present("Loaded:"),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for zoomed border indicator on heavy console log",
		driver.ScreenRegion(),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}

	// Verify at least one stage boundary line from the Jenkins build is rendered on screen.
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying Jenkins stage boundary %q visible on screen", stageName),
		logPane,
		driver.Present(stageName),
	); err != nil {
		return err
	}

	displayedTotal, err := extractLoadedTotal(ctx, sess)
	if err != nil {
		return err
	}
	if !withinLineTolerance(displayedTotal, jenkinsLines, 2) {
		return fmt.Errorf("displayed log total %d does not match Jenkins consoleText line count %d (±2)", displayedTotal, jenkinsLines)
	}
	if err := sess.Note(fmt.Sprintf("log-heavy-job total match: displayed=%d jenkins=%d", displayedTotal, jenkinsLines)); err != nil {
		return err
	}

	if err := verifyLogChunkedNavigation(ctx, sess, logPane, displayedTotal); err != nil {
		return err
	}
	if err := verifyLogHeavySearchAndMatches(ctx, sess, logPane, expectedMatches); err != nil {
		return err
	}
	return verifyLogWrapToggle(ctx, sess, logPane)
}

func verifyLogChunkedNavigation(ctx context.Context, sess DriverSession, logPane driver.RegionSpec, total int) error {
	// Jump to tail with G -> Scroll: 100% and loaded window ends at total.
	if err := sess.SendKeys(ctx, "G"); err != nil {
		return fmt.Errorf("jumping to bottom with G: %w", err)
	}
	tailRe := regexp.MustCompile(fmt.Sprintf(logLoadedTailFmt, total, total))
	if err := mustWait(ctx, sess, "waiting for tail chunk after G",
		logPane,
		driver.PresentRegex(logScrollBottomRe),
		driver.PresentRegex(tailRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-nav-01-tail"); err != nil {
		return err
	}

	// Jump back to top with gg chord -> Line: 1 | ... Scroll: 0%.
	if err := sess.Type(ctx, "gg"); err != nil {
		return fmt.Errorf("jumping to top with gg: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for top chunk after gg",
		logPane,
		driver.PresentRegex(logScrollTopRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}

	// Page down with `{` and confirm Line number advances > 1.
	if err := sess.SendKeys(ctx, "{"); err != nil {
		return fmt.Errorf("paging down with {: %w", err)
	}
	lineAfterDown, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n > 1 })
	if err != nil {
		return fmt.Errorf("expected Line > 1 after paging down with {: %w", err)
	}

	// Page up with `}` and confirm Line number decreases back toward 1.
	if err := sess.SendKeys(ctx, "}"); err != nil {
		return fmt.Errorf("paging up with }: %w", err)
	}
	lineAfterUp, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n < lineAfterDown })
	if err != nil {
		return fmt.Errorf("expected Line < %d after paging up with }: %w", lineAfterDown, err)
	}
	return sess.Note(fmt.Sprintf("chunked nav verified: total=%d downLine=%d upLine=%d", total, lineAfterDown, lineAfterUp))
}

func verifyLogHeavySearchAndMatches(ctx context.Context, sess DriverSession, logPane driver.RegionSpec, expectedTotal int) error {
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("opening log search input: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for log search input",
		logPane, driver.PresentRegex(logScopeSearchInputRe)); err != nil {
		return err
	}
	if err := sess.Type(ctx, logHeavySearchQuery); err != nil {
		return fmt.Errorf("typing search query %q: %w", logHeavySearchQuery, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting search query: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for 1/%d match counter and cursor row", expectedTotal),
		logPane,
		driver.PresentRegex(matchCounterRe(1, expectedTotal)),
		driver.PresentRegex(logCursorSearchRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-nav-02-search-1"); err != nil {
		return err
	}

	// Step forward 3 matches with nnn -> 4/N.
	if err := sess.Type(ctx, "nnn"); err != nil {
		return fmt.Errorf("stepping forward 3 matches with nnn: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for 4/%d match counter and cursor row", expectedTotal),
		logPane,
		driver.PresentRegex(matchCounterRe(4, expectedTotal)),
		driver.PresentRegex(logCursorSearchRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-nav-03-search-4"); err != nil {
		return err
	}

	// Step back 1 match with p -> 3/N.
	if err := sess.SendKeys(ctx, "p"); err != nil {
		return fmt.Errorf("stepping backward 1 match with p: %w", err)
	}
	return mustWait(ctx, sess, fmt.Sprintf("waiting for 3/%d match counter and cursor row", expectedTotal),
		logPane,
		driver.PresentRegex(matchCounterRe(3, expectedTotal)),
		driver.PresentRegex(logCursorSearchRe),
		driver.AbsentRegex(navLogPendingRe),
	)
}

func verifyLogWrapToggle(ctx context.Context, sess DriverSession, logPane driver.RegionSpec) error {
	// Toggle wrap ON with w -> toolbar flips from □ wrap to ■ wrap.
	if err := mustWait(ctx, sess, "confirming initial wrap-off toolbar hint",
		logPane, driver.PresentRegex(logWrapOffHintRe)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "w"); err != nil {
		return fmt.Errorf("toggling wrap on with w: %w", err)
	}
	if err := mustWait(ctx, sess, "confirming wrap-on toolbar hint",
		logPane, driver.PresentRegex(logWrapOnHintRe)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-nav-04-wrap-on"); err != nil {
		return err
	}

	// Toggle wrap OFF again with w.
	if err := sess.SendKeys(ctx, "w"); err != nil {
		return fmt.Errorf("toggling wrap off with w: %w", err)
	}
	return mustWait(ctx, sess, "confirming wrap-off toolbar hint after toggle",
		logPane, driver.PresentRegex(logWrapOffHintRe))
}

func waitLogLinePredicate(ctx context.Context, sess DriverSession, pred func(int) bool) (int, error) {
	var line int
	err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return false, err
		}
		n, ok := parseLogLineNumber(screen)
		if !ok || !pred(n) {
			return false, nil
		}
		line = n
		return true, nil
	})
	if err != nil {
		return 0, err
	}
	return line, nil
}

func parseLogLineNumber(screen string) (int, bool) {
	m := logLineNumberRe.FindStringSubmatch(screen)
	if len(m) < 2 {
		return 0, false
	}
	var n int
	if _, err := fmt.Sscanf(m[1], "%d", &n); err != nil {
		return 0, false
	}
	return n, true
}

func fetchFirstFixtureStage(ctx context.Context, sess DriverSession, jobURLPath string, buildNum int) (string, error) {
	apiPath := fmt.Sprintf("%s/%d/wfapi/describe", strings.TrimRight(jobURLPath, "/"), buildNum)
	raw, err := sess.Jenkins(ctx, apiPath)
	if err != nil {
		return "", fmt.Errorf("fetching fixture stages from %s: %w", apiPath, err)
	}
	var desc fixtureRunDescribe
	if err := json.Unmarshal(raw, &desc); err != nil {
		return "", fmt.Errorf("parsing fixture stages from %s: %w", apiPath, err)
	}
	if len(desc.Stages) == 0 || strings.TrimSpace(desc.Stages[0].Name) == "" {
		return "", fmt.Errorf("fixture %s #%d returned no named stages", jobURLPath, buildNum)
	}
	return desc.Stages[0].Name, nil
}

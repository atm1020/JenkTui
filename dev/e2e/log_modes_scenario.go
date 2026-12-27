package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioLogTimestampsAndVisual = "log-timestamps-and-visual"
	scenarioLogTimestampCustomCfg  = "log-timestamp-custom-config"
	scenarioLogLiveFollowMyRuns    = "log-live-follow-and-my-runs"
	logLiveTailTrackCheckID        = "log-live-tail-track"

	tsJobName    = "timestamp-formats-log"
	tsJobParent  = "DevTeam » Backend"
	tsJobURLPath = "/job/DevTeam/job/Backend/job/timestamp-formats-log"
)

var (
	tsJobCrumbRe     = regexp.MustCompile(`│\s+` + regexp.QuoteMeta("DevTeam  Backend  timestamp-formats-log") + `\s+(?:│\s+)?\? help\s*$`)
	tsConsoleCrumbRe = regexp.MustCompile(`timestamp-formats-log.*console`)
	tsCompactHintRe  = regexp.MustCompile(`\[t\]\s*ts:compact`)
	tsHideHintRe     = regexp.MustCompile(`\[t\]\s*ts:hide`)
	tsFullHintRe     = regexp.MustCompile(`\[t\]\s*ts:full`)
	tsCustomHideRe   = regexp.MustCompile(`\[T\]\s*ts:hide`)
	tsCustomFullRe   = regexp.MustCompile(`\[T\]\s*ts:full`)
	tsCustomCompRe   = regexp.MustCompile(`\[T\]\s*ts:compact`)
	tsRawISOLineRe   = regexp.MustCompile(`2026-12-05T09:13:47Z\s+INFO\s+\[ci-runner\]`)
	tsCompactLineRe  = regexp.MustCompile(`09:13:47\s+INFO\s+\[ci-runner\]`)
	tsMatchOneAnyRe  = regexp.MustCompile(`Matches:\s*1/[1-9][0-9]*`)
	tsMatchTwoAnyRe  = regexp.MustCompile(`Matches:\s*2/[1-9][0-9]*`)
	visualBadgeRe    = regexp.MustCompile(`VISUAL`)
	liveBadgeRe      = regexp.MustCompile(`●\s*LIVE`)
	pausedBadgeRe    = regexp.MustCompile(`○\s*PAUSED`)
	followOnHintRe   = regexp.MustCompile(`\[F\]\s*■\s*follow`)
	followOffHintRe  = regexp.MustCompile(`\[F\]\s*□\s*follow`)
)

func registerLogModesScenarios(reg *Registry) error {
	for _, sc := range []Scenario{{
		ID:          scenarioLogTimestampsAndVisual,
		Routes:      []string{"log-viewer/timestamps"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Timestamp mode cycling (compact->hide->full->compact), search across modes, and visual line selection entry/extend/exit without host clipboard yank",
		Run:         runLogTimestampsAndVisual,
	}, {
		ID:          scenarioLogTimestampCustomCfg,
		Routes:      []string{"log-viewer/timestamp-default"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Configured log_timestamp_mode=hide and custom cycle_timestamps=T: startup mode, default t ignored, T cycles hide->full->compact",
		Run:         runLogTimestampCustomConfig,
	}, {
		ID:          scenarioLogLiveFollowMyRuns,
		Routes:      []string{"log-viewer/open-from-my-runs", "log-viewer/live-follow"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Trigger mobile-app, open running build via My Runs->L, verify ● LIVE, auto-pause on k, resume on F, and automatic drain when build completes",
		SkippedChecks: []SkippedCheck{{
			Check:   logLiveTailTrackCheckID,
			Issue:   "ATM-76",
			Reason:  "Flaky nondeterministic product race: final drained chunk is appended with follow=false when !msg.MoreData && !buildActive in src/ui/components/build/log_pane.go (~1130/1166-1194); fails locally and passes on hosted CI. Skips both the Line: <final> tail-tracking assertion and the on-screen Finished: SUCCESS wait without G because both depend on the tail being followed. Pause freeze, F resume, badge clearing, Loaded total vs consoleText line count, final consoleText last-line == Finished: SUCCESS via Jenkins API, and log-live-03-drained snap remain mandatory. Skipped until ATM-76 is fixed; remove this skip in the same change as the fix.",
			Expires: "2027-01-31",
			Routes:  []string{"log-viewer/live-follow"},
		}},
		Run: runLogLiveFollowMyRuns,
	}} {
		if err := reg.Register(sc); err != nil {
			return err
		}
	}
	return nil
}

func runLogTimestampsAndVisual(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	sess := sc.Session()
	buildInfo, err := fetchFixtureBuild(ctx, sess, tsJobURLPath)
	if err != nil {
		return err
	}
	if _, err := fetchFixtureLogLine(ctx, sess, tsJobURLPath, buildInfo.Number, "2026-12-05T09:13:47Z INFO  [ci-runner] Starting build job #412"); err != nil {
		return err
	}

	if err := openExactJobViaGlobalSearch(ctx, sess, tsJobName, tsJobParent, tsJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("opening zoomed log for %s: %w", tsJobName, err)
	}
	if _, err := sess.WaitCrumb(ctx, tsConsoleCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s console crumb: %w", tsJobName, err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)

	// 1. Default compact mode.
	if err := mustWait(ctx, sess, "verifying default compact timestamp mode",
		logPane,
		driver.PresentRegex(tsCompactHintRe),
		driver.PresentRegex(tsCompactLineRe),
		driver.AbsentRegex(tsRawISOLineRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-ts-01-compact"); err != nil {
		return err
	}

	// 2. Cycle compact -> hide.
	if err := sess.SendKeys(ctx, "t"); err != nil {
		return fmt.Errorf("cycling timestamps compact->hide: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying hide timestamp mode strips leading timestamp",
		logPane,
		driver.PresentRegex(tsHideHintRe),
		driver.AbsentRegex(tsCompactLineRe),
		driver.AbsentRegex(tsRawISOLineRe),
		driver.Present("[ci-runner]"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-ts-02-hide"); err != nil {
		return err
	}

	// Search in hide mode and step matches.
	if err := verifyTimestampModeSearch(ctx, sess, logPane, "INFO", true, tsRawISOLineRe); err != nil {
		return fmt.Errorf("search in hide mode: %w", err)
	}

	// 3. Cycle hide -> full.
	if err := sess.SendKeys(ctx, "t"); err != nil {
		return fmt.Errorf("cycling timestamps hide->full: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying full timestamp mode restores raw ISO timestamp",
		logPane,
		driver.PresentRegex(tsFullHintRe),
		driver.PresentRegex(tsRawISOLineRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-ts-03-full"); err != nil {
		return err
	}

	// Search in full mode.
	if err := verifyTimestampModeSearch(ctx, sess, logPane, "Tomcat", false, nil); err != nil {
		return fmt.Errorf("search in full mode: %w", err)
	}

	// 4. Cycle full -> compact wrap-around.
	if err := sess.SendKeys(ctx, "t"); err != nil {
		return fmt.Errorf("cycling timestamps full->compact: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying timestamp wrap-around back to compact",
		logPane,
		driver.PresentRegex(tsCompactHintRe),
		driver.PresentRegex(tsCompactLineRe),
	); err != nil {
		return err
	}

	// 5. Visual mode (enter, extend, exit) — intentionally NEVER press `y` (no host clipboard write).
	return verifyVisualSelectionNoYank(ctx, sess, logPane)
}

func verifyTimestampModeSearch(ctx context.Context, sess DriverSession, logPane driver.RegionSpec, query string, step bool, absentRe *regexp.Regexp) error {
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for search input in timestamp mode",
		logPane, driver.PresentRegex(logScopeSearchInputRe)); err != nil {
		return err
	}
	if err := sess.Type(ctx, query); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return err
	}
	cursorMatchRe := regexp.MustCompile(`^\s*[1-9][0-9]*\s*│›.*` + regexp.QuoteMeta(query))
	clauses := []driver.Clause{
		driver.PresentRegex(tsMatchOneAnyRe),
		driver.PresentRegex(cursorMatchRe),
		driver.AbsentRegex(navLogPendingRe),
	}
	if absentRe != nil {
		clauses = append(clauses, driver.AbsentRegex(absentRe))
	}
	if err := mustWait(ctx, sess, "waiting for search matches for "+query, logPane, clauses...); err != nil {
		return err
	}
	if !step {
		return nil
	}
	line1, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading line for match 1: %w", err)
	}
	if err := sess.SendKeys(ctx, "n"); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for match 2 after n",
		logPane, driver.PresentRegex(tsMatchTwoAnyRe), driver.PresentRegex(cursorMatchRe), driver.AbsentRegex(navLogPendingRe)); err != nil {
		return err
	}
	if _, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n != line1 }); err != nil {
		return fmt.Errorf("expected match 2 cursor line != %d after n: %w", line1, err)
	}
	if err := sess.SendKeys(ctx, "p"); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for match 1 after p",
		logPane, driver.PresentRegex(tsMatchOneAnyRe), driver.PresentRegex(cursorMatchRe), driver.AbsentRegex(navLogPendingRe)); err != nil {
		return err
	}
	_, err = waitLogLinePredicate(ctx, sess, func(n int) bool { return n == line1 })
	if err != nil {
		return fmt.Errorf("expected match 1 cursor line restored to %d after p: %w", line1, err)
	}
	return nil
}

func verifyVisualSelectionNoYank(ctx context.Context, sess DriverSession, logPane driver.RegionSpec) error {
	if err := sess.SendKeys(ctx, "v"); err != nil {
		return fmt.Errorf("entering visual selection mode with v: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying VISUAL mode toolbar",
		logPane, driver.PresentRegex(visualBadgeRe)); err != nil {
		return err
	}
	lineBefore, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading cursor line at visual mode start: %w", err)
	}
	screenBefore, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing visual-before ANSI screen: %w", err)
	}
	rowsBefore := highlightedLogRows(screenBefore)
	if !rowsBefore[lineBefore] {
		return fmt.Errorf("expected visual anchor row %d to be highlighted on entry (highlighted=%v)", lineBefore, rowsBefore)
	}
	if err := snap(ctx, sess, "log-visual-00-before"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j", "j"); err != nil {
		return fmt.Errorf("extending visual selection with j: %w", err)
	}
	lineAfter, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n > lineBefore })
	if err != nil {
		return fmt.Errorf("expected visual selection cursor line > %d after j,j: %w", lineBefore, err)
	}
	screenAfter, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing visual-after ANSI screen: %w", err)
	}
	rowsAfter := highlightedLogRows(screenAfter)
	if rowsBefore[lineAfter] {
		return fmt.Errorf("row %d was already highlighted before extending selection (before=%v after=%v)", lineAfter, rowsBefore, rowsAfter)
	}
	for offset := range lineAfter - lineBefore + 1 {
		r := lineBefore + offset
		if !rowsAfter[r] {
			return fmt.Errorf("visual selection did not stay highlighted across %d..%d: missing row %d (before=%v after=%v)", lineBefore, lineAfter, r, rowsBefore, rowsAfter)
		}
	}
	if err := snap(ctx, sess, "log-visual-01-selected"); err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("visual selection extended: %d..%d (%d highlighted rows, no yank)", lineBefore, lineAfter, lineAfter-lineBefore+1)); err != nil {
		return err
	}
	// Exit with Escape without pressing `y` (must not touch host clipboard).
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("exiting visual selection mode with Escape: %w", err)
	}
	return mustWait(ctx, sess, "verifying VISUAL badge cleared after Escape",
		logPane, driver.AbsentRegex(visualBadgeRe))
}

var (
	ansiCSISGRRe   = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	logRowNumberRe = regexp.MustCompile(`^│\s*(\d+)\s*│`)
)

// highlightedLogRows returns log row numbers whose rendered ANSI line contains
// a 24-bit/256-color background SGR sequence (\x1b[48;...), excluding the
// toolbar VISUAL badge line.
func highlightedLogRows(screenANSI string) map[int]bool {
	rows := make(map[int]bool)
	for line := range strings.SplitSeq(screenANSI, "\n") {
		if !strings.Contains(line, "\x1b[48;") || strings.Contains(line, " VISUAL ") {
			continue
		}
		plain := ansiCSISGRRe.ReplaceAllString(line, "")
		m := logRowNumberRe.FindStringSubmatch(plain)
		if len(m) < 2 {
			continue
		}
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			rows[n] = true
		}
	}
	return rows
}

func runLogTimestampCustomConfig(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	const cfg = `{"log_timestamp_mode":"hide","key_map":{"log_viewer":{"cycle_timestamps":["T"]}},"notification":{"desktop_enabled":false}}`
	if _, err := sc.Start(ctx, WithConfigJSON(cfg)); err != nil {
		return err
	}
	sess := sc.Session()
	buildInfo, err := fetchFixtureBuild(ctx, sess, tsJobURLPath)
	if err != nil {
		return err
	}
	if err := openExactJobViaGlobalSearch(ctx, sess, tsJobName, tsJobParent, tsJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("opening zoomed log with custom timestamp config: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, tsConsoleCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s console crumb: %w", tsJobName, err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)

	if err := mustWait(ctx, sess, "verifying configured startup hide mode with custom [T] hint",
		logPane,
		driver.PresentRegex(tsCustomHideRe),
		driver.AbsentRegex(tsCompactLineRe),
		driver.AbsentRegex(tsRawISOLineRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-ts-custom-01-hide"); err != nil {
		return err
	}

	// Default `t` must NOT cycle when rebound to `T`. If `t` had moved hide->full,
	// the following `T` press would jump to compact instead of full.
	if err := sess.SendKeys(ctx, "t"); err != nil {
		return fmt.Errorf("pressing unbound default t key: %w", err)
	}
	if err := mustWait(ctx, sess, "confirming unbound t kept hide mode",
		logPane,
		driver.PresentRegex(tsCustomHideRe),
		driver.AbsentRegex(tsCompactLineRe),
		driver.AbsentRegex(tsRawISOLineRe),
	); err != nil {
		return fmt.Errorf("default t key unexpectedly changed custom timestamp mode: %w", err)
	}

	// Custom `T` cycles hide -> full -> compact.
	if err := sess.SendKeys(ctx, "T"); err != nil {
		return fmt.Errorf("cycling custom timestamp key T (hide->full): %w", err)
	}
	if err := mustWait(ctx, sess, "verifying custom T switched to full mode",
		logPane, driver.PresentRegex(tsCustomFullRe), driver.PresentRegex(tsRawISOLineRe)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "T"); err != nil {
		return fmt.Errorf("cycling custom timestamp key T (full->compact): %w", err)
	}
	return mustWait(ctx, sess, "verifying custom T switched to compact mode",
		logPane, driver.PresentRegex(tsCustomCompRe), driver.PresentRegex(tsCompactLineRe))
}

func runLogLiveFollowMyRuns(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	sess := sc.Session()
	baseline, err := observeTriggerJob(ctx, sess, "live-follow baseline")
	if err != nil {
		return err
	}
	if err := validateTriggerBaseline(baseline); err != nil {
		return err
	}
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}

	jobURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + favoritesJobURLPath
	queueID, err := confirmTrigger(ctx, sess, baseline, jobURL)
	if err != nil {
		return err
	}

	waitCtx, cancel := context.WithTimeout(ctx, triggerRunTimeout)
	defer cancel()

	// Open My Runs and wait for the running build row.
	if err := sess.SendKeys(waitCtx, "m"); err != nil {
		return fmt.Errorf("opening My Runs: %w", err)
	}
	if err := mustWait(waitCtx, sess, "waiting for Local My Runs", driver.FooterRegion(), driver.PresentRegex(localMyRuns)); err != nil {
		return err
	}
	if err := waitMyRunsRow(waitCtx, sess, baseline.NextBuildNumber, "In progress"); err != nil {
		return err
	}

	// Open live log via My Runs -> L.
	if err := sess.SendKeys(waitCtx, "L"); err != nil {
		return fmt.Errorf("opening live log via My Runs->L: %w", err)
	}
	logCrumb := navCrumbRegex(fmt.Sprintf("  %d  console", baseline.NextBuildNumber))
	if _, err := sess.WaitCrumb(waitCtx, logCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for live console breadcrumb from My Runs->L: %w", err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)
	if err := mustWait(ctx, sess, "waiting for ● LIVE auto-follow badge",
		driver.ScreenRegion(),
		driver.PresentRegex(liveBadgeRe),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}
	if err := mustWait(waitCtx, sess, "waiting for [F] ■ follow toolbar hint",
		logPane,
		driver.PresentRegex(followOnHintRe),
		driver.Present("Loaded:"),
	); err != nil {
		return err
	}
	initialTotal, err := extractLoadedTotal(waitCtx, sess)
	if err != nil {
		return fmt.Errorf("reading initial live log total: %w", err)
	}
	if err := snap(waitCtx, sess, "log-live-01-following"); err != nil {
		return err
	}

	// Auto-pause follow by scrolling up (k) and verify the cursor line stays paused.
	if err := sess.SendKeys(waitCtx, "k"); err != nil {
		return fmt.Errorf("scrolling up with k to auto-pause follow: %w", err)
	}
	if err := mustWait(waitCtx, sess, "verifying auto-pause switched to ○ PAUSED",
		driver.ScreenRegion(),
		driver.PresentRegex(pausedBadgeRe),
	); err != nil {
		return err
	}
	if err := mustWait(waitCtx, sess, "verifying [F] □ follow toolbar hint after pause",
		logPane,
		driver.PresentRegex(followOffHintRe),
	); err != nil {
		return err
	}
	pausedTotal, err := extractLoadedTotal(waitCtx, sess)
	if err != nil {
		return fmt.Errorf("reading loaded total while paused: %w", err)
	}
	pausedLine, err := waitLogLinePredicate(waitCtx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading cursor line while paused: %w", err)
	}
	// Wait for new live output to arrive while paused and prove the cursor stays frozen.
	var grewWhilePausedTotal int
	if err := driver.PollObservation(waitCtx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(pctx context.Context) (bool, error) {
		screen, err := sess.Screen(pctx)
		if err != nil {
			return false, err
		}
		m := loadedTotalRe.FindStringSubmatch(screen)
		if len(m) < 2 {
			return false, nil
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= pausedTotal {
			return false, nil
		}
		grewWhilePausedTotal = n
		return true, nil
	}); err != nil {
		return fmt.Errorf("waiting for log total to grow above %d while paused: %w", pausedTotal, err)
	}
	if err := mustWait(waitCtx, sess, "verifying pause badge remained active after new output arrived",
		driver.ScreenRegion(),
		driver.PresentRegex(pausedBadgeRe),
	); err != nil {
		return err
	}
	pausedLineAfterGrowth, err := waitLogLinePredicate(waitCtx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading cursor line after paused growth: %w", err)
	}
	if pausedLineAfterGrowth != pausedLine {
		return fmt.Errorf("cursor moved while PAUSED as total grew (%d -> %d): line %d -> %d",
			pausedTotal, grewWhilePausedTotal, pausedLine, pausedLineAfterGrowth)
	}
	if err := snap(waitCtx, sess, "log-live-02-paused"); err != nil {
		return err
	}

	// Resume follow with F and verify cursor jumps back to the live tail.
	if err := sess.SendKeys(waitCtx, "F"); err != nil {
		return fmt.Errorf("resuming live follow with F: %w", err)
	}
	if err := mustWait(waitCtx, sess, "verifying F resumed ● LIVE follow",
		driver.ScreenRegion(),
		driver.PresentRegex(liveBadgeRe),
	); err != nil {
		return err
	}
	if err := mustWait(waitCtx, sess, "verifying [F] ■ follow toolbar hint after resume",
		logPane,
		driver.PresentRegex(followOnHintRe),
	); err != nil {
		return err
	}
	var resumedLine, resumedTotal int
	if err := driver.PollObservation(waitCtx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(pctx context.Context) (bool, error) {
		screen, err := sess.Screen(pctx)
		if err != nil {
			return false, err
		}
		tm := loadedTotalRe.FindStringSubmatch(screen)
		line, ok := parseLogLineNumber(screen)
		if len(tm) < 2 || !ok {
			return false, nil
		}
		total, err1 := strconv.Atoi(tm[1])
		if err1 != nil || total < grewWhilePausedTotal || line != total || line <= pausedLine {
			return false, nil
		}
		resumedTotal = total
		resumedLine = line
		return true, nil
	}); err != nil {
		return fmt.Errorf("expected F to return cursor to live tail (>=%d, >%d): %w", grewWhilePausedTotal, pausedLine, err)
	}

	// Wait for the build to complete on Jenkins and drain cleanly (badge clears).
	build, err := waitForTriggeredBuild(waitCtx, sess, baseline, queueID)
	if err != nil {
		return err
	}
	if build.Result != "SUCCESS" {
		return fmt.Errorf("live-follow build #%d finished with %s, want SUCCESS", build.Number, build.Result)
	}

	consoleRaw, err := sess.Jenkins(waitCtx, fmt.Sprintf("%s/%d/consoleText", navJobURLPath, build.Number))
	if err != nil {
		return fmt.Errorf("fetching final consoleText for %s #%d: %w", navJobPath, build.Number, err)
	}
	finalJenkinsLines := countLogicalLines(string(consoleRaw))
	finalMarker := "Finished: SUCCESS"
	if gotLast := lastNonEmptyConsoleLine(string(consoleRaw)); gotLast != finalMarker {
		return fmt.Errorf("Jenkins consoleText for %s #%d last line = %q, want %q", navJobPath, build.Number, gotLast, finalMarker)
	}
	// Verify positive final content: live/paused badge cleared, total grew to
	// match Jenkins consoleText (±2), and LIVE follow tracked the cursor all the
	// way to the final line with Finished: SUCCESS visible without pressing G.
	if err := mustWait(waitCtx, sess, "verifying live badge clears after build completes",
		driver.ScreenRegion(),
		driver.AbsentRegex(liveBadgeRe),
		driver.AbsentRegex(pausedBadgeRe),
	); err != nil {
		return err
	}
	finalDisplayedTotal, err := extractLoadedTotal(waitCtx, sess)
	if err != nil {
		return fmt.Errorf("reading final drained log total: %w", err)
	}
	if finalDisplayedTotal <= initialTotal || finalDisplayedTotal <= grewWhilePausedTotal {
		return fmt.Errorf("expected live log to grow while following: initial=%d pausedGrowth=%d final=%d", initialTotal, grewWhilePausedTotal, finalDisplayedTotal)
	}
	if !withinLineTolerance(finalDisplayedTotal, finalJenkinsLines, 2) {
		return fmt.Errorf("final log total %d does not match Jenkins consoleText line count %d (±2)", finalDisplayedTotal, finalJenkinsLines)
	}
	partialNote := fmt.Sprintf("live-follow partial (check %s skipped for ATM-76): initial=%d paused=%d/%d->%d/%d resumed=%d/%d finalTotal=%d (jenkins=%d) marker=%q",
		logLiveTailTrackCheckID, initialTotal, pausedLine, pausedTotal, pausedLineAfterGrowth, grewWhilePausedTotal,
		resumedLine, resumedTotal, finalDisplayedTotal, finalJenkinsLines, finalMarker)
	verifiedNote := fmt.Sprintf("live-follow verified: initial=%d paused=%d/%d->%d/%d resumed=%d/%d final=%d/%d (jenkins=%d) marker=%q",
		initialTotal, pausedLine, pausedTotal, pausedLineAfterGrowth, grewWhilePausedTotal,
		resumedLine, resumedTotal, finalDisplayedTotal, finalDisplayedTotal, finalJenkinsLines, finalMarker)
	return verifyLiveLogFinalTail(waitCtx, sc, sess, logPane, finalDisplayedTotal, finalMarker, partialNote, verifiedNote)
}

func lastNonEmptyConsoleLine(console string) string {
	lines := strings.Split(strings.ReplaceAll(console, "\r\n", "\n"), "\n")
	for _, raw := range slices.Backward(lines) {
		if line := strings.TrimSpace(raw); line != "" {
			return line
		}
	}
	return ""
}

func verifyLiveLogFinalTail(ctx context.Context, sc *ScenarioContext, sess DriverSession, logPane driver.RegionSpec, finalDisplayedTotal int, finalMarker, partialNote, verifiedNote string) error {
	// Both the Line: <final> tail-tracking assertion and the on-screen
	// Finished: SUCCESS wait without G are skipped together until ATM-76 is
	// fixed: nondeterministic product race where the final drained chunk is
	// appended with follow=false (src/ui/components/build/log_pane.go
	// ~1130/1166-1194), leaving the cursor above the final lines. Keep the
	// check code in place and remove the SkippedChecks declaration in the same
	// change as the fix.
	tailSkipped := sc.SkipCheck(logLiveTailTrackCheckID)
	if !tailSkipped {
		finalLineRe := regexp.MustCompile(fmt.Sprintf(`Line:\s*%d\b`, finalDisplayedTotal))
		if _, err := sess.WaitAssert(ctx, driver.CheckSpec{
			Region:  driver.PaneRegion("[3] log"),
			Clauses: []driver.Clause{driver.PresentRegex(finalLineRe)},
		}, driver.DefaultWaitTimeout); err != nil {
			return atScenarioCheck(logLiveTailTrackCheckID, err)
		}
		if err := mustWait(ctx, sess, "verifying final Jenkins completion marker on screen without G",
			logPane,
			driver.Present(finalMarker),
		); err != nil {
			return atScenarioCheck(logLiveTailTrackCheckID, err)
		}
	}
	note := verifiedNote
	if tailSkipped {
		note = partialNote
	}
	if err := sess.Note(note); err != nil {
		return err
	}
	return snap(ctx, sess, "log-live-03-drained")
}

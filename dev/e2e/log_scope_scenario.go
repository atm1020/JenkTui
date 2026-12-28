package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioLogScopeFocusControls = "log-scope-focus-controls"
	logScopeWrapFullCheckID       = "log-scope-wrap-full-total"
)

var (
	logScopeStageNoteRe   = regexp.MustCompile(`^Stage: .+`)
	logScopeStepNoteRe    = regexp.MustCompile(`^.+ › .+$`)
	logScopeOutsideNoteRe = regexp.MustCompile(`^Outside Stages \(Pre & Post\)$`)
	logScopeSidebarRe     = regexp.MustCompile(`\[\\\] stages`)
	logScopeSearchInputRe = regexp.MustCompile(`Search in logs\.\.\.`)
)

func registerLogScopeScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioLogScopeFocusControls,
		Routes: []string{
			"log-viewer/open-from-job",
			"log-viewer/focus-inline",
			"log-viewer/sidebar",
			"log-viewer/scopes",
			"log-viewer/search-bridge",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Job->L zoomed console entry, sidebar toggle/navigation/dismiss, inline pane focus, search bridge from stages, and full/stage/step/outside scope cycling with content changes",
		Exception: &ScenarioException{
			Issue:   "ATM-72",
			Reason:  "Wrapping step -> outside -> full via s, s switches the toolbar pill and border note to full while leaving the log buffer and Loaded: total stuck on outside (1-30/30)",
			Expires: "2027-01-31",
			Failure: &ExpectedAssertion{
				Check:  logScopeWrapFullCheckID,
				Region: `pane("[3] log")`,
				Clause: `present(/Loaded:\s*[0-9]+-[0-9]+/73\b/)`,
			},
		},
		Run: runLogScopeFocusControls,
	})
}

func runLogScopeFocusControls(ctx context.Context, sc *ScenarioContext) error {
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
	buildInfo, err := fetchFixtureBuild(ctx, sess, navJobURLPath)
	if err != nil {
		return err
	}
	stages, err := fetchFixtureStages(ctx, sess, navJobURLPath, buildInfo.Number)
	if err != nil {
		return err
	}
	consoleRaw, err := sess.Jenkins(ctx, fmt.Sprintf("%s/%d/consoleText", navJobURLPath, buildInfo.Number))
	if err != nil {
		return fmt.Errorf("fetching consoleText for %s #%d: %w", navJobPath, buildInfo.Number, err)
	}
	consoleText := string(consoleRaw)
	if err := sess.Note(fmt.Sprintf("log-scope fixture %s #%d (%d stages, %d bytes)", navJobPath, buildInfo.Number, len(stages), len(consoleRaw))); err != nil {
		return err
	}

	if err := openExactJobViaGlobalSearch(ctx, sess, navJobName, navJobParent, navJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}

	if err := verifyLogOpenFromJob(ctx, sess, buildInfo.Number); err != nil {
		return err
	}
	if err := verifyLogSidebarLifecycle(ctx, sess, buildInfo.Number, stages); err != nil {
		return err
	}
	if err := verifyLogInlineFocusAndSearchBridge(ctx, sess, stages); err != nil {
		return err
	}
	return verifyFullLogScopeCycling(ctx, sess, buildInfo.Number, stages, consoleText)
}

func verifyLogOpenFromJob(ctx context.Context, sess DriverSession, buildNum int) error {
	if err := sess.SendKeys(ctx, "L"); err != nil {
		return fmt.Errorf("opening zoomed log from job via L: %w", err)
	}
	logCrumb := navCrumbRegex(fmt.Sprintf("  %d  console", buildNum))
	if _, err := sess.WaitCrumb(ctx, logCrumb, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for console crumb after Job->L: %w", err)
	}
	logPane := driver.PaneRegionRegex(navLogRe)
	if err := mustWait(ctx, sess, "waiting for zoomed full console from Job->L",
		logPane,
		driver.BorderNoteRegex(regexp.MustCompile(fmt.Sprintf(`^Full Console \(#%d\)(?:$| · )`, buildNum))),
		driver.Present("Loaded:"),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for zoomed border indicator from Job->L",
		driver.ScreenRegion(),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "log-scope-01-job-open")
}

func verifyLogSidebarLifecycle(ctx context.Context, sess DriverSession, buildNum int, stages []fixtureStage) error {
	sidebarPane := driver.PaneRegionRegex(logScopeSidebarRe)
	logPane := driver.PaneRegionRegex(navLogRe)

	if err := sess.SendKeys(ctx, `\`); err != nil {
		return fmt.Errorf("opening zoomed log sidebar: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for zoomed log sidebar with expanded %q and first step selected", stages[0].Name),
		sidebarPane,
		driver.Present(stages[0].Name),
		driver.Selected("Print Message"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-scope-02-sidebar-open"); err != nil {
		return err
	}

	// Move down inside the sidebar and assert selection actually moved to the next row.
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving down in zoomed log sidebar: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying sidebar selection moved to Shell Script after j",
		sidebarPane,
		driver.Selected("Shell Script"),
	); err != nil {
		return err
	}

	// Return focus to the log pane with Enter while keeping the sidebar visible.
	// Prove focus moved to the log pane by sending j and confirming the log cursor
	// advances while the sidebar selection stays on Shell Script.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing log from sidebar with Enter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying sidebar stays open after Enter focuses log",
		driver.ScreenRegion(),
		driver.PresentRegex(logScopeSidebarRe),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}
	lineBefore, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading log line after Enter from sidebar: %w", err)
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving down in log pane after Enter from sidebar: %w", err)
	}
	if _, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n > lineBefore }); err != nil {
		return fmt.Errorf("expected log cursor line > %d after Enter->j (proving Enter focused log): %w", lineBefore, err)
	}
	if err := mustWait(ctx, sess, "verifying sidebar selection stayed on Shell Script after Enter->j",
		sidebarPane,
		driver.Selected("Shell Script"),
	); err != nil {
		return err
	}

	// First Escape closes only the sidebar, staying zoomed.
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("closing log sidebar with Escape: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying sidebar closed while log remains zoomed",
		driver.ScreenRegion(),
		driver.AbsentRegex(logScopeSidebarRe),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-scope-03-sidebar-closed"); err != nil {
		return err
	}

	// Unzoom with z back to the split Build view, then re-zoom with z.
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("unzooming log with z: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying split build #%d layout after z unzoom", buildNum),
		driver.ScreenRegion(),
		driver.Present("[1] stages"),
		driver.Present("[2] steps"),
		driver.Present("[3] log"),
		driver.Absent("zoomed"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "3"); err != nil {
		return fmt.Errorf("focusing [3] log before re-zoom: %w", err)
	}
	if err := sess.SendKeys(ctx, "z"); err != nil {
		return fmt.Errorf("re-zooming log with z: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying log re-zoomed with z",
		logPane,
		driver.Present("Loaded:"),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying zoomed indicator after re-zoom",
		driver.ScreenRegion(),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}

	// Unzoom and focus [1] stages directly via 1.
	if err := sess.SendKeys(ctx, "1"); err != nil {
		return fmt.Errorf("unzooming log with 1: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying 1 unzoomed to split layout",
		driver.ScreenRegion(),
		driver.Present("[1] stages"),
		driver.Present("[2] steps"),
		driver.Present("[3] log"),
		driver.Absent("zoomed"),
	); err != nil {
		return err
	}
	// Confirm stage[0] is selected after 1 unzoomed (do NOT send k, since k wraps index 0 -> last stage).
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying stage %q selected before inline focus test", stages[0].Name),
		driver.PaneRegionRegex(navStagesRe),
		selectedStage(stages[0].Name),
	); err != nil {
		return err
	}

	// Re-zoom and unzoom directly via 2 (steps pane).
	if err := sess.SendKeys(ctx, "3", "z"); err != nil {
		return fmt.Errorf("re-zooming log before testing 2 unzoom: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying zoomed indicator before 2 unzoom",
		driver.ScreenRegion(),
		driver.Present("zoomed"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "2"); err != nil {
		return fmt.Errorf("unzooming log with 2: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying 2 unzoomed to split layout",
		driver.ScreenRegion(),
		driver.Present("[1] stages"),
		driver.Present("[2] steps"),
		driver.Present("[3] log"),
		driver.Absent("zoomed"),
	); err != nil {
		return err
	}

	// Reset log cursor to top so full-scope stage sync returns to stages[0].
	if err := sess.SendKeys(ctx, "3"); err != nil {
		return fmt.Errorf("focusing [3] log to reset cursor: %w", err)
	}
	if err := sess.Type(ctx, "gg"); err != nil {
		return fmt.Errorf("jumping log to top with gg: %w", err)
	}
	return mustWait(ctx, sess, "verifying log reset to Line: 1",
		driver.PaneRegionRegex(navLogRe),
		driver.PresentRegex(regexp.MustCompile(`Line:\s*1\b`)),
	)
}

func verifyLogInlineFocusAndSearchBridge(ctx context.Context, sess DriverSession, stages []fixtureStage) error {
	stagesPane := driver.PaneRegionRegex(navStagesRe)
	stepsPane := driver.PaneRegionRegex(navStepsRe)
	logPane := driver.PaneRegionRegex(navLogRe)

	// Focus [1] stages -> verify stages[0] is selected, then j moves to stages[1] and updates [2] steps.
	if err := sess.SendKeys(ctx, "1"); err != nil {
		return fmt.Errorf("focusing [1] stages: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying initial stage %q selected in [1] stages", stages[0].Name),
		stagesPane, selectedStage(stages[0].Name)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving down in focused [1] stages: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying stage selection moved to %q after 1->j", stages[1].Name),
		stagesPane, selectedStage(stages[1].Name)); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying [2] steps reflects %q", stages[1].Name),
		stepsPane, driver.Present("Stage: "+stages[1].Name)); err != nil {
		return err
	}

	// Focus [3] log directly with 3 -> verify j moves the log cursor without changing stage selection.
	if err := sess.SendKeys(ctx, "3"); err != nil {
		return fmt.Errorf("focusing [3] log via 3: %w", err)
	}
	lineBefore, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading initial log line after focusing [3] log: %w", err)
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving down in focused [3] log: %w", err)
	}
	if _, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n > lineBefore }); err != nil {
		return fmt.Errorf("expected log cursor line > %d after 3->j: %w", lineBefore, err)
	}
	if err := mustWait(ctx, sess, "verifying stage selection stayed on "+stages[1].Name+" during log scroll",
		stagesPane, selectedStage(stages[1].Name)); err != nil {
		return err
	}

	// Tab from [3] log wraps back to [1] stages -> confirm focused indicator / k moves selection back to stages[0].
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("cycling focus via Tab from [3] log: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Tab focused [1] stages (stage selection still visible)",
		stagesPane, selectedStage(stages[1].Name)); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "k"); err != nil {
		return fmt.Errorf("moving up in [1] stages after Tab: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying Tab returned focus to [1] stages (k selected %q)", stages[0].Name),
		stagesPane, selectedStage(stages[0].Name)); err != nil {
		return err
	}

	// Shift+Tab (BTab) from [1] stages wraps back to [3] log -> j advances log cursor without changing stages[0].
	lineBeforeShiftTab, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n >= 1 })
	if err != nil {
		return fmt.Errorf("reading log line before Shift+Tab: %w", err)
	}
	if err := sess.SendKeys(ctx, "BTab"); err != nil {
		return fmt.Errorf("cycling focus via Shift+Tab (BTab) from [1] stages: %w", err)
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving down in [3] log after Shift+Tab: %w", err)
	}
	if _, err := waitLogLinePredicate(ctx, sess, func(n int) bool { return n > lineBeforeShiftTab }); err != nil {
		return fmt.Errorf("expected log cursor line > %d after Shift+Tab->j (proving Shift+Tab focused [3] log): %w", lineBeforeShiftTab, err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying stage stayed on %q during Shift+Tab->j", stages[0].Name),
		stagesPane, selectedStage(stages[0].Name)); err != nil {
		return err
	}

	// Return to [1] stages via Tab so search bridge runs from [1] stages.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("returning focus to [1] stages via Tab: %w", err)
	}
	if err := mustWait(ctx, sess, fmt.Sprintf("verifying [1] stages active with %q selected", stages[0].Name),
		stagesPane, selectedStage(stages[0].Name)); err != nil {
		return err
	}

	// Search bridge: press `/` from [1] stages -> opens search input inside [3] log.
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("invoking search bridge / from [1] stages: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying search input opened in [3] log via / from stages",
		logPane,
		driver.PresentRegex(logScopeSearchInputRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "log-scope-04-search-bridge"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("exiting search input via Escape: %w", err)
	}
	return mustWait(ctx, sess, "verifying search input exited after Escape",
		logPane,
		driver.AbsentRegex(logScopeSearchInputRe),
	)
}

func verifyFullLogScopeCycling(ctx context.Context, sess DriverSession, buildNum int, stages []fixtureStage, consoleText string) error {
	logPane := driver.PaneRegionRegex(navLogRe)
	fullNoteRe := regexp.MustCompile(fmt.Sprintf(`^Full Console \(#%d\)(?:$| · )`, buildNum))

	// Ensure we start in full scope and capture its visible content line count/text.
	if err := mustWait(ctx, sess, "verifying initial full scope before cycling",
		logPane,
		driver.BorderNoteRegex(fullNoteRe),
		driver.Present("Loaded:"),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	fullTotal, err := extractLoadedTotal(ctx, sess)
	if err != nil {
		return fmt.Errorf("reading full-scope loaded total: %w", err)
	}
	stageHeader := fmt.Sprintf("[Pipeline] { (%s)", stages[0].Name)
	const (
		startPipelineMarker = "[Pipeline] Start of Pipeline"
		preStageHeader      = "── Pre-stage"
		stepEchoMarker      = "[Pipeline] echo"
		stepShellMarker     = "[Pipeline] sh"
	)
	for _, marker := range []string{stageHeader, startPipelineMarker, stepEchoMarker, stepShellMarker} {
		if !strings.Contains(consoleText, marker) {
			return fmt.Errorf("Jenkins consoleText missing expected marker %q", marker)
		}
	}

	// Cycle: full -> stage
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope full->stage: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for stage scope border note, content, and settled load",
		logPane,
		driver.BorderNoteRegex(logScopeStageNoteRe),
		driver.Present(stageHeader),
		driver.Present(stepEchoMarker),
		driver.Present(stepShellMarker),
		driver.Absent(startPipelineMarker),
		driver.Absent(preStageHeader),
		driver.AbsentRegex(fullNoteRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	stageTotal, err := extractLoadedTotal(ctx, sess)
	if err != nil {
		return fmt.Errorf("reading stage-scope loaded total: %w", err)
	}
	if stageTotal >= fullTotal {
		return fmt.Errorf("stage scope did not narrow log output: stage=%d full=%d (stages=%d)", stageTotal, fullTotal, len(stages))
	}
	if err := snap(ctx, sess, "log-scope-05-scope-stage"); err != nil {
		return err
	}

	// Cycle: stage -> step
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope stage->step: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for step scope border note, narrowed content, and settled load",
		logPane,
		driver.BorderNoteRegex(logScopeStepNoteRe),
		driver.Present("Loaded:"),
		driver.Present(stepEchoMarker),
		driver.Absent(stageHeader),
		driver.Absent(stepShellMarker),
		driver.Absent(preStageHeader),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	stepTotal, err := extractLoadedTotal(ctx, sess)
	if err != nil {
		return fmt.Errorf("reading step-scope loaded total: %w", err)
	}
	if stepTotal >= stageTotal || stepTotal >= fullTotal {
		return fmt.Errorf("step scope did not strictly narrow stage output: step=%d stage=%d full=%d", stepTotal, stageTotal, fullTotal)
	}
	if err := snap(ctx, sess, "log-scope-06-scope-step"); err != nil {
		return err
	}

	// Cycle: step -> outside
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope step->outside: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for outside scope border note, pre-stage content, and settled load",
		logPane,
		driver.BorderNoteRegex(logScopeOutsideNoteRe),
		driver.Present("Loaded:"),
		driver.Present(preStageHeader),
		driver.Present(startPipelineMarker),
		driver.Absent(stageHeader),
		driver.Absent(stepEchoMarker),
		driver.Absent(stepShellMarker),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}
	outsideTotal, err := extractLoadedTotal(ctx, sess)
	if err != nil {
		return fmt.Errorf("reading outside-scope loaded total: %w", err)
	}
	if outsideTotal >= fullTotal || outsideTotal == stageTotal || outsideTotal == stepTotal {
		return fmt.Errorf("outside scope total did not change distinctly from full/stage/step: outside=%d stage=%d step=%d full=%d", outsideTotal, stageTotal, stepTotal, fullTotal)
	}
	if err := snap(ctx, sess, "log-scope-07-scope-outside"); err != nil {
		return err
	}

	// Reverse cycle with S: outside -> step (verify both border note and restored total).
	if err := sess.SendKeys(ctx, "S"); err != nil {
		return fmt.Errorf("reverse-cycling log scope outside->step with S: %w", err)
	}
	stepTotalRe := regexp.MustCompile(fmt.Sprintf(`Loaded:\s*[0-9]+-[0-9]+/%d\b`, stepTotal))
	if err := mustWait(ctx, sess, "waiting for step scope after reverse cycle S",
		logPane,
		driver.BorderNoteRegex(logScopeStepNoteRe),
		driver.PresentRegex(stepTotalRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}

	// Forward cycle twice: step -> outside -> full
	if err := sess.SendKeys(ctx, "s", "s"); err != nil {
		return fmt.Errorf("cycling log scope back to full: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for full scope wrap-around border note",
		logPane,
		driver.BorderNoteRegex(fullNoteRe),
		driver.AbsentRegex(navLogPendingRe),
	); err != nil {
		return err
	}

	// Sanity check consoleText line count correlates reasonably with initial fullTotal.
	consoleLines := countLogicalLines(consoleText)
	if !withinLineTolerance(fullTotal, consoleLines, 2) {
		return fmt.Errorf("full log total %d does not match Jenkins consoleText line count %d (±2)", fullTotal, consoleLines)
	}
	if err := sess.Note(fmt.Sprintf("scope totals before wrap: full=%d (jenkins=%d), stage=%d, step=%d, outside=%d", fullTotal, consoleLines, stageTotal, stepTotal, outsideTotal)); err != nil {
		return err
	}

	// Tracked under ATM-72: wrapping step -> outside -> full switches the
	// toolbar pill and border note to full while leaving the log buffer and
	// Loaded: total stuck on outside (1-30/30). Assert exact full total as an
	// expected failure on pane("[3] log").
	fullTotalRe := regexp.MustCompile(fmt.Sprintf(`Loaded:\s*[0-9]+-[0-9]+/%d\b`, fullTotal))
	_, err = sess.WaitAssert(ctx, driver.CheckSpec{
		Region:  driver.PaneRegion("[3] log"),
		Clauses: []driver.Clause{driver.PresentRegex(fullTotalRe)},
	}, driver.DefaultWaitTimeout)
	return atScenarioCheck(logScopeWrapFullCheckID, err)
}

var loadedTotalRe = regexp.MustCompile(`Loaded:\s*[0-9]+-[0-9]+/([0-9]+)`)

func extractLoadedTotal(ctx context.Context, sess DriverSession) (int, error) {
	var total int
	err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return false, err
		}
		m := loadedTotalRe.FindStringSubmatch(screen)
		if len(m) < 2 {
			return false, nil
		}
		var n int
		if _, err := fmt.Sscanf(m[1], "%d", &n); err != nil || n <= 0 {
			return false, nil
		}
		total = n
		return true, nil
	})
	if err != nil {
		return 0, fmt.Errorf("waiting for Loaded: a-b/N status line: %w", err)
	}
	return total, nil
}

func countLogicalLines(text string) int {
	trimmed := strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

func withinLineTolerance(got, want, tol int) bool {
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	return diff <= tol
}

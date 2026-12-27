package main

import (
	"context"
	"fmt"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioParallelBuildLogs = "parallel-build-logs"
	webappUnitLogMarker       = "Running unit tests..."
	webappIntegrationMarker   = "Running integration tests..."
)

var (
	treeBranchRe    = regexp.MustCompile(`[├└]─`)
	fullConsoleNote = regexp.MustCompile(`^Full Console\b`)
	stageScopeNote  = regexp.MustCompile(`^Stage: Unit(?:$| · )`)
	stepScopeBorder = regexp.MustCompile(`^Unit › .+`)
	outsideScopeRe  = regexp.MustCompile(`^Outside Stages`)
)

func registerParallelBuildScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioParallelBuildLogs,
		Routes: []string{
			"job-and-build/build-parallel-stages",
			"job-and-build/build-step-log",
			"log-viewer/focus-inline",
			"log-viewer/scopes",
		},
		Suite:       FullSuiteName,
		SeedProfile: SeedProfileSmoke,
		Description: "Parallel branch tree rendering on webapp-build, wrapper skip to Unit, steps-to-inline-log drill-in (both full-log jump and scoped step-log branches), scoped log cycling (full/stage/step/outside) with de-interleaving, pane help, and back navigation",
		Run:         runParallelBuildLogs,
	})
}

func runParallelBuildLogs(ctx context.Context, sc *ScenarioContext) error {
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
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}

	sess := sc.Session()
	buildInfo, err := fetchFixtureBuild(ctx, sess, webappJobURLPath)
	if err != nil {
		return err
	}
	if _, err := fetchFixtureLogLine(ctx, sess, webappJobURLPath, buildInfo.Number, webappUnitLogMarker); err != nil {
		return err
	}
	if _, err := fetchFixtureLogLine(ctx, sess, webappJobURLPath, buildInfo.Number, webappIntegrationMarker); err != nil {
		return err
	}
	if err := sess.Note(fmt.Sprintf("Jenkins fixture %s parallel build #%d (%s)", webappJobPath, buildInfo.Number, buildInfo.Result)); err != nil {
		return err
	}

	if err := openJobViaGlobalSearch(ctx, sess, webappJobName, webappJobPath, webappJobParent, webappJobCrumbRe, buildInfo.Number); err != nil {
		return err
	}

	// Verify job [2] stages renders parallel branches with tree connectors.
	jobStagesPane := driver.PaneRegionRegex(jobStagesPaneRe)
	if err := mustWait(ctx, sess, "verifying parallel branches in job [2] stages preview",
		jobStagesPane,
		driver.Present("Install"),
		driver.Present("Parallel Tests"),
		driver.Present("Unit"),
		driver.Present("Integration"),
		driver.Present("Lint"),
		driver.Present("Bundle"),
		driver.PresentRegex(treeBranchRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-01-job-parallel-stages"); err != nil {
		return err
	}

	// Open the completed parallel build.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening webapp-build #%d: %w", buildInfo.Number, err)
	}
	buildCrumbRe := webappCrumbRegex(fmt.Sprintf("  %d", buildInfo.Number))
	if _, err := sess.WaitCrumb(ctx, buildCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for webapp-build #%d breadcrumb: %w", buildInfo.Number, err)
	}
	if err := waitBuildLoaded(ctx, sess, buildInfo.Number); err != nil {
		return err
	}

	stagesPane := driver.PaneRegionRegex(navStagesRe)
	if err := mustWait(ctx, sess, "verifying build [1] stages renders parallel tree",
		stagesPane,
		driver.Present("Install"),
		driver.Present("Parallel Tests"),
		driver.Present("Unit"),
		driver.Present("Integration"),
		driver.Present("Lint"),
		driver.Present("Bundle"),
		driver.PresentRegex(treeBranchRe),
		selectedStage("Install"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-02-build-parallel-stages"); err != nil {
		return err
	}

	// Press j from Install: must skip the empty Parallel Tests wrapper and focus Unit directly.
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving from Install to Unit in [1] stages: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying wrapper skip lands on Unit",
		stagesPane, selectedTimelineStage("Unit")); err != nil {
		return err
	}
	stepsPane := driver.PaneRegionRegex(navStepsRe)
	if err := mustWait(ctx, sess, "verifying [2] steps shows Stage: Unit",
		stepsPane, driver.Present("Stage: Unit")); err != nil {
		return err
	}

	// Branch 1 (full-log jump): wait for the full console log to load and index
	// so Enter on a step deterministically jumps within full-log mode instead of
	// racing loadFullLog.
	logPane := driver.PaneRegionRegex(navLogRe)
	if err := mustWait(ctx, sess, "waiting for full console log to load in [3] log",
		logPane,
		driver.BorderNoteRegex(fullConsoleNote),
		driver.Present("Loaded:"),
	); err != nil {
		return err
	}

	// Focus [2] steps and press Enter to jump to the step within full-log mode (footer keeps console).
	if err := sess.SendKeys(ctx, "2"); err != nil {
		return fmt.Errorf("focusing [2] steps pane for full-log jump: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("jumping to step in full-log mode from [2] steps: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying full-log jump keeps Full Console and shows Unit output",
		logPane,
		driver.BorderNoteRegex(fullConsoleNote),
		driver.Present(webappUnitLogMarker),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying footer keeps console suffix in full-log mode",
		driver.FooterRegion(),
		driver.Present("console"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-03a-full-log-jump"); err != nil {
		return err
	}

	// Branch 2 (scoped step log): leave full-log mode first so Enter on a step
	// deterministically enters logModeStep rather than racing the background full-log load.
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope out of full mode to Stage: Unit: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Stage: Unit scope before scoped step drill-in",
		logPane,
		driver.BorderNoteRegex(stageScopeNote),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "2"); err != nil {
		return fmt.Errorf("focusing [2] steps pane for scoped step log: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("drilling into scoped step log from [2] steps: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying inline [3] log shows scoped Unit step output",
		logPane,
		driver.BorderNoteRegex(stepScopeBorder),
		driver.Present(webappUnitLogMarker),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying footer stays scoped without console suffix",
		driver.FooterRegion(),
		driver.Absent("console"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-03-step-log-inline"); err != nil {
		return err
	}

	// Cycle log scopes from step scope: S -> Stage: Unit (de-interleaved) -> s -> step -> s -> Outside Stages -> S, S back.
	if err := verifyLogScopeCycling(ctx, sess, logPane); err != nil {
		return err
	}

	// Verify pane-sensitive help on [3] log shows zoom log and not zoom stages.
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("opening [3] log help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpZoomLogRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("log pane help missing 'zoom log': %w", err)
	}
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("closing [3] log help: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying [3] log help closed",
		driver.ScreenRegion(),
		driver.AbsentRegex(helpZoomLogRe),
	); err != nil {
		return err
	}

	// Return to [1] stages and back to job page cleanly.
	if err := sess.SendKeys(ctx, "1"); err != nil {
		return fmt.Errorf("returning focus to [1] stages: %w", err)
	}
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back from build #%d to %s: %w", buildInfo.Number, webappJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, webappJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after back: %w", webappJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, buildInfo.Number); err != nil {
		return err
	}
	return snap(ctx, sess, "par-05-back-job")
}

func verifyLogScopeCycling(ctx context.Context, sess DriverSession, logPane driver.RegionSpec) error {
	// S -> Stage: Unit from step scope (de-interleaved: Unit log present, Integration log absent).
	if err := sess.SendKeys(ctx, "S"); err != nil {
		return fmt.Errorf("cycling log scope back to stage: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Stage: Unit scope de-interleaves Integration output",
		logPane,
		driver.BorderNoteRegex(stageScopeNote),
		driver.Present(webappUnitLogMarker),
		driver.Absent(webappIntegrationMarker),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-04a-scope-stage"); err != nil {
		return err
	}

	// s -> step scope.
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope to step: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying step scope border rendered",
		logPane,
		driver.BorderNoteRegex(stepScopeBorder),
	); err != nil {
		return err
	}

	// s -> Outside Stages (Pre & Post).
	if err := sess.SendKeys(ctx, "s"); err != nil {
		return fmt.Errorf("cycling log scope to outside stages: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Outside Stages scope rendered",
		logPane,
		driver.BorderNoteRegex(outsideScopeRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "par-04b-scope-outside"); err != nil {
		return err
	}

	// S cycles backward from Outside Stages -> step -> Stage: Unit.
	if err := sess.SendKeys(ctx, "S", "S"); err != nil {
		return fmt.Errorf("cycling log scope backward with S: %w", err)
	}
	return mustWait(ctx, sess, "verifying S cycles back to Stage: Unit",
		logPane,
		driver.BorderNoteRegex(stageScopeNote),
		driver.Present(webappUnitLogMarker),
	)
}

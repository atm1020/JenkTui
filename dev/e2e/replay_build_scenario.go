package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	replayBuildID  = "replay-build-navigation"
	replaySuite    = "replay-proof"
	replayBuildAPI = navJobURLPath + "/api/json?tree=lastCompletedBuild[number,result]"
)

func registerReplayBuild(reg *Registry) {
	reg.MustRegister(Scenario{
		ID: replayBuildID, Suite: replaySuite, SeedProfile: SeedProfileSmoke, RecipeID: "job-and-build",
		Routes: []string{
			"search-and-browse/open-key", "search-and-browse/query-job", "job-and-build/job-from-search", "job-and-build/build-from-job",
		},
		Description: "Replayable Global Search journey to the exact seeded mobile-app build",
		Run: func(ctx context.Context, sc *ScenarioContext) error {
			return (&replayBuildRun{}).run(ctx, sc)
		},
	})
}

type replayBuildStep struct {
	spec replayStepSpec
	run  func(context.Context, *ScenarioContext, *replayBuildRun) error
}

type replayBuildRun struct {
	plan         *replayPlan // nil on an ordinary recording run
	build        int
	outcome      driver.EventOutcome
	step         replayStepSpec
	signal       string
	err          error
	observations []replayObservation
}

func (r *replayBuildRun) run(ctx context.Context, sc *ScenarioContext) error {
	for _, step := range replayBuildSteps() {
		r.step = step.spec
		r.err = step.run(ctx, sc, r)
		r.outcome = driver.OutcomeForError(r.err)
		r.signal = replaySignal(r.err)
		ev := driver.RecordedEvent{Kind: driver.EventAssert, Name: replayMarker + r.step.id, Outcome: r.outcome, Actual: r.signal}
		if r.err != nil {
			ev.Error = r.err.Error()
		}
		sc.Recorder().Record(ev)
		r.observations = append(r.observations, replayObservation{r.step.id, r.outcome, r.signal})
		if r.err != nil {
			return r.stepError()
		}
		if r.plan != nil && r.step.id == r.plan.failure.step {
			// There is no recorded continuation to run, even if the current
			// scenario has more actions beyond this point.
			return nil
		}
	}
	return nil
}

func (r *replayBuildRun) stepError() error { return fmt.Errorf("%s: %w", r.step.id, r.err) }

func replaySignal(err error) string {
	if err == nil {
		return ""
	}
	var assertion *driver.AssertError
	if errors.As(err, &assertion) && assertion.CaptureErr == nil && !errors.Is(err, driver.ErrPaneDead) {
		if assertion.ResolvedRect == nil {
			return "region"
		}
		if len(assertion.Failures) > 0 {
			return "mismatch"
		}
	}
	return "error"
}

func replayBuildSpecs() []replayStepSpec {
	var specs []replayStepSpec
	for _, step := range replayBuildSteps() {
		specs = append(specs, step.spec)
	}
	return specs
}

func replayBuildSteps() []replayBuildStep {
	search := driver.DialogRegion(navSearchTitle)
	return []replayBuildStep{
		{
			spec: replayStepSpec{id: "baseline", precondition: true, trace: []replayTrace{{kind: driver.EventPrecondition, name: "verify_baseline", target: string(SeedProfileSmoke)}}},
			run: func(ctx context.Context, sc *ScenarioContext, r *replayBuildRun) error {
				if r.plan != nil {
					if !replayLoopback(sc.Env.JenkinsURL) || sc.Env.SeedProfile != sc.Scenario.SeedProfile {
						return errors.New("fresh backend did not report the expected loopback smoke fixture")
					}
					if replayFixtureDigest(sc.Env.FixtureVersion) != r.plan.fixture {
						return errors.New("fresh seed fixture digest differs from the original")
					}
				}
				return sc.VerifyBaseline(ctx)
			},
		},
		{
			spec: replayStepSpec{id: "terminal-home", precondition: true, trace: []replayTrace{
				{kind: driver.EventLifecycle, name: "up"},
				{kind: driver.EventPrecondition, name: "doctor", target: "before"},
				{kind: driver.EventSnap, name: "snap", target: "before"},
			}},
			run: func(ctx context.Context, sc *ScenarioContext, r *replayBuildRun) error {
				var opts []StartOption
				if r.plan != nil {
					opts = append(opts, WithTerminalSize(r.plan.terminal.Cols, r.plan.terminal.Rows))
				}
				up, err := sc.Start(ctx, opts...)
				if err == nil && up.State != "home" {
					err = errors.New("terminal did not start on home")
				}
				return err
			},
		},
		{
			spec: replayStepSpec{id: "fixture-build", precondition: true, trace: []replayTrace{{kind: driver.EventJenkins, name: "jenkins_get", target: replayBuildAPI}}},
			run: func(ctx context.Context, sc *ScenarioContext, r *replayBuildRun) error {
				build, err := fetchFixtureBuild(ctx, sc.Session(), navJobURLPath)
				if err == nil && build.Result != "SUCCESS" {
					err = errors.New("fixture last completed build must be successful")
				}
				if err == nil {
					r.build = build.Number
				}
				return err
			},
		},
		replayKey("open-search", "C-p"),
		replayCheck("search-ready", search, func(_ int) []driver.Clause {
			return []driver.Clause{driver.Present(navSearchTitle)}
		}),
		{
			spec: replayStepSpec{id: "type-fixture-job", trace: []replayTrace{{kind: driver.EventAction, name: "type", input: "[REDACTED_INPUT]", sensitive: true}}},
			run: func(ctx context.Context, sc *ScenarioContext, _ *replayBuildRun) error {
				return sc.Session().Type(ctx, navJobName)
			},
		},
		replayKey("submit-search", "Enter"),
		replayCheck("exact-job-selected", search, func(_ int) []driver.Clause {
			return []driver.Clause{
				driver.SelectedRegex(regexp.MustCompile(`\s` + regexp.QuoteMeta(navJobName) + `(?:\s|$)`)),
				driver.PresentRegex(regexp.MustCompile(`^\s*` + regexp.QuoteMeta(navJobParent) + `\s*$`)),
			}
		}),
		replayKey("open-job", "Enter"),
		{
			spec: replayStepSpec{id: "job-ready", trace: []replayTrace{{kind: driver.EventWait, name: "crumb", target: "footer"}}},
			run: func(ctx context.Context, sc *ScenarioContext, _ *replayBuildRun) error {
				_, err := sc.Session().WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout)
				return err
			},
		},
		replayCheck("fixture-build-selected", driver.PaneRegionRegex(navBuildsRe), func(n int) []driver.Clause {
			return jobSelectionCheck(n).Clauses
		}),
		replayKey("open-build", "Enter"),
		replayCheck("build-details-ready", driver.ScreenRegion(), func(_ int) []driver.Clause {
			return []driver.Clause{driver.Present("Stage ID:"), driver.AbsentRegex(navLoadingRe)}
		}),
		replayCheck("exact-build-header", driver.PaneRegion("build"), func(n int) []driver.Clause {
			return []driver.Clause{driver.PresentRegex(regexp.MustCompile(fmt.Sprintf(`\bBuild #%d\b`, n)))}
		}),
	}
}

func replayKey(id, key string) replayBuildStep {
	return replayBuildStep{
		spec: replayStepSpec{id: id, trace: []replayTrace{{kind: driver.EventAction, name: "keys", input: key}}},
		run: func(ctx context.Context, sc *ScenarioContext, _ *replayBuildRun) error {
			return sc.Session().SendKeys(ctx, key)
		},
	}
}

func replayCheck(id string, region driver.RegionSpec, clauses func(int) []driver.Clause) replayBuildStep {
	return replayBuildStep{
		spec: replayStepSpec{id: id, trace: []replayTrace{{kind: driver.EventAssert, name: "assert", target: region.String()}}},
		run: func(ctx context.Context, sc *ScenarioContext, r *replayBuildRun) error {
			return mustWait(ctx, sc.Session(), id, region, clauses(r.build)...)
		},
	}
}

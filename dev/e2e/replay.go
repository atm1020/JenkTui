package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	replayReproduced = "reproduced"
	replayPassed     = "not reproduced"
	replayDiverged   = "divergent failure"
	replayUnmet      = "unmet precondition"
)

type replayObservation struct {
	Step    string              `json:"step"`
	Outcome driver.EventOutcome `json:"outcome"`
	Signal  string              `json:"signal,omitempty"`
}

type replayReport struct {
	Version       int                 `json:"version"`
	Verdict       string              `json:"verdict"`
	Step          string              `json:"step"`
	Reason        string              `json:"reason"`
	Scenario      string              `json:"scenario"`
	OriginalSeq   int                 `json:"original_failed_event"`
	Original      replayObservation   `json:"original_failure"`
	RunID         string              `json:"run_id,omitempty"`
	ScenarioRunID string              `json:"scenario_run_id,omitempty"`
	FixtureBuild  int                 `json:"fixture_build,omitempty"`
	Steps         []replayObservation `json:"steps"`
	Evidence      string              `json:"evidence,omitempty"`
}

func runReplayCLI(ctx context.Context, bundle string, reg *Registry, deps cliDeps, stdout, stderr io.Writer) int {
	scenario, ok := reg.byID[replayBuildID]
	if !ok {
		fmt.Fprintln(stderr, "e2e replay: unmet precondition at scenario: replay recipe is not registered")
		return 2
	}
	plan, err := loadReplayPlan(bundle, scenario, replayBuildSpecs())
	if err != nil {
		fmt.Fprintf(stderr, "e2e replay: unmet precondition at %s\n", err)
		return 2
	}

	repo := deps.repoRoot
	if repo == "" {
		repo, err = driver.FindRepoRoot(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "e2e replay: unmet precondition at setup: cannot locate repository")
			return 2
		}
	}
	out, err := newReplayEvidenceDir(repo, bundle)
	if err != nil {
		fmt.Fprintln(stderr, "e2e replay: unmet precondition at evidence: cannot create separate evidence directory")
		return 2
	}
	report, canceled := executeReplay(ctx, scenario, plan, repo, out, deps)
	if err := writeReplayReport(out, report); err != nil {
		fmt.Fprintln(stderr, "e2e replay: divergent failure at evidence: cannot write replay report")
		return 1
	}
	fmt.Fprintf(stdout, "e2e replay: %s at %s: %s (report: %s)\n", report.Verdict, report.Step, report.Reason, filepath.Join(out, "replay.json"))
	if canceled {
		return 130
	}
	switch report.Verdict {
	case replayReproduced, replayPassed:
		return 0
	case replayUnmet:
		return 2
	default:
		return 1
	}
}

func newReplayEvidenceDir(repo, bundle string) (string, error) {
	root := filepath.Join(repo, "dist", "e2e-replay")
	original, err := os.Stat(bundle)
	if err != nil {
		return "", err
	}
	// Refuse to create a child in the input bundle even if a local directory
	// alias in the evidence path points into it.
	for dir := root; ; dir = filepath.Dir(dir) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			for ancestor := resolved; ; ancestor = filepath.Dir(ancestor) {
				info, err := os.Stat(ancestor)
				if err != nil || os.SameFile(info, original) {
					return "", errors.New("evidence must be outside the input bundle")
				}
				if filepath.Dir(ancestor) == ancestor {
					break
				}
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return "", err
		}
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, "replay-")
}

func executeReplay(ctx context.Context, scenario Scenario, plan replayPlan, repo, out string, deps cliDeps) (report replayReport, canceled bool) {
	report = replayReport{
		Version: 1, Scenario: scenario.ID, OriginalSeq: plan.failure.seq, Steps: []replayObservation{},
		Original: replayObservation{plan.failure.step, plan.failure.outcome, plan.failure.signal},
	}
	// The shared runner generates raw transcripts, logs and DB backups. Keep
	// them private and temporary; publish only the sanitized evidence below.
	scratch, err := os.MkdirTemp(out, ".work-")
	if err != nil {
		report.setVerdict(replayUnmet, "setup", "cannot create disposable replay state")
		return report, false
	}
	defer func() {
		if err := os.RemoveAll(scratch); err != nil {
			report.setVerdict(replayDiverged, "cleanup", "could not discard private scratch state")
		}
	}()

	run := &replayBuildRun{plan: &plan}
	scenario.Run = run.run
	reg := NewRegistry()
	reg.MustRegister(scenario)
	runner := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot: repo, EvidenceRoot: filepath.Join(scratch, "evidence"), StateRoot: filepath.Join(scratch, "state"),
		Selection: Selection{ScenarioIDs: []string{scenario.ID}}, CommandArgs: []string{"-replay"},
		Builder: deps.builder, Env: deps.env, SessionFactory: deps.sessionFactory,
	})
	suite, _ := runner.Run(ctx)
	report.RunID = suite.RunID
	if len(suite.Scenarios) != 0 {
		report.ScenarioRunID = makeScenarioRunID(suite.RunID, 1, scenario.ID)
	}
	report.FixtureBuild = run.build
	report.Steps = append(report.Steps, run.observations...)
	classifyReplay(&report, suite, run, ctx.Err() != nil)
	if len(suite.Scenarios) == 1 && !suite.cleanupFailed {
		evidence, err := publishReplayEvidence(suite, out, scratch)
		if err != nil {
			report.setVerdict(replayDiverged, "evidence", "could not publish fresh sanitized evidence")
		} else {
			report.Evidence = evidence
		}
	}
	return report, ctx.Err() != nil || suite.Canceled
}

func (r *replayReport) setVerdict(verdict, step, reason string) {
	r.Verdict, r.Step, r.Reason = verdict, step, reason
}

func classifyReplay(report *replayReport, suite SuiteReport, run *replayBuildRun, canceled bool) {
	switch {
	case suite.cleanupFailed:
		report.setVerdict(replayDiverged, "cleanup", "suite cleanup or evidence safety check failed")
	case canceled || suite.Canceled:
		step := run.step.id
		if step == "" {
			step = "setup"
		}
		report.setVerdict(replayUnmet, step, "replay was canceled")
	case len(suite.Scenarios) == 0:
		report.setVerdict(replayUnmet, "setup", "build or disposable Jenkins startup did not complete")
	case run.step.id == "":
		report.setVerdict(replayDiverged, "setup", "scenario did not start")
	case run.err != nil && run.step.precondition:
		report.setVerdict(replayUnmet, run.step.id, "required fixture or terminal condition failed")
	case run.step.id != run.plan.failure.step:
		report.setVerdict(replayDiverged, run.step.id, "replay stopped before the original failure")
	case run.err == nil && !suite.Passed:
		report.setVerdict(replayDiverged, "lifecycle", "the original step passed but terminal lifecycle checks failed")
	case run.err == nil:
		report.setVerdict(replayPassed, run.step.id, "the original failing step passed")
	case suite.Scenarios[0].Error != run.stepError().Error():
		report.setVerdict(replayDiverged, run.step.id, "the step failed with an additional scenario or terminal lifecycle failure")
	case run.outcome == run.plan.failure.outcome && run.signal == run.plan.failure.signal &&
		(run.signal != "error" || run.outcome == driver.OutcomeTimeout || run.outcome == driver.OutcomeDead):
		report.setVerdict(replayReproduced, run.step.id, "the same step failed with the same observation class")
	default:
		report.setVerdict(replayDiverged, run.step.id, "the original step failed with a different or inconclusive observation")
	}
}

func publishReplayEvidence(suite SuiteReport, out, scratch string) (string, error) {
	dir := suite.Scenarios[0].EvidenceDir
	rel, err := filepath.Rel(scratch, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("scenario evidence escaped private state")
	}
	bundle := filepath.Join(dir, BundleDirName)
	if _, err := os.Stat(filepath.Join(bundle, bundleManifestFile)); err == nil {
		return BundleDirName, os.Rename(bundle, filepath.Join(out, BundleDirName))
	} else if !errors.Is(err, os.ErrNotExist) || !suite.Scenarios[0].Passed {
		return "", errors.New("fresh failure bundle unavailable")
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	data, err := readReplayFile(root, "after.ansi")
	if err != nil {
		return "", err
	}
	var secrets []string
	if suite.Environment != nil {
		secrets = append(secrets, suite.Environment.Token)
	}
	home, _ := os.UserHomeDir()
	san := NewSanitizer(Sanitizer{Secrets: secrets, RealHome: home, StateDir: scratch, Limits: DefaultBundleSizeLimits()})
	screen, _ := san.SanitizeANSI(string(data))
	if strings.TrimSpace(screen) == "" || san.IsUnsafe([]byte(screen)) {
		return "", errors.New("fresh screen unsafe or empty")
	}
	return "after.ansi", os.WriteFile(filepath.Join(out, "after.ansi"), []byte(screen), 0o600)
}

func writeReplayReport(dir string, report replayReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "replay.json"), append(data, '\n'), 0o600)
}

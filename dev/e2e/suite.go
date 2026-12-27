package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

var suiteRunIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

const (
	defaultSuiteTimeout   = 5 * time.Minute
	defaultPollInterval   = 2 * time.Second
	defaultTeardownWindow = 45 * time.Second
)

// BinaryBuilder builds the JenkTui binary once per suite invocation.
type BinaryBuilder func(ctx context.Context, repoRoot, outputPath string) (string, error)

// ScenarioExecutor executes one selected scenario inside the started suite.
type ScenarioExecutor func(ctx context.Context, req ScenarioExecRequest) ScenarioResult

// ScenarioExecRequest passes suite-owned resources into ScenarioExecutor.
type ScenarioExecRequest struct {
	SuiteRunID      string
	Index           int
	Scenario        Scenario
	Env             EnvInfo
	EnvStartOptions EnvStartOptions
	EnvBackend      EnvironmentBackend
	BinaryPath      string
	SuiteStateDir   string
	SuiteEvidDir    string
	RepoRoot        string
	CommandArgs     []string
	FailFast        bool
	Stdout          io.Writer
	Stderr          io.Writer
}

// SuiteConfig configures a single E2E suite invocation.
type SuiteConfig struct {
	RepoRoot      string
	StateRoot     string
	EvidenceRoot  string
	FailureOutput string
	RunID         string
	Port          int
	Image         string
	Timeout       time.Duration
	PollInterval  time.Duration
	FailFast      bool
	CommandArgs   []string
	Selection     Selection
	Stdout        io.Writer
	Stderr        io.Writer

	// Injectable dependencies for offline lifecycle tests.
	Builder        BinaryBuilder
	Env            EnvironmentBackend
	SessionFactory SessionFactory
	Executor       ScenarioExecutor
}

// ScenarioResult records the outcome of one scenario execution.
type ScenarioResult struct {
	ID              string             `json:"id"`
	Suite           string             `json:"suite"`
	Routes          []string           `json:"routes,omitempty"`
	Passed          bool               `json:"passed"`
	Skipped         bool               `json:"skipped,omitempty"`
	ExpectedFailure bool               `json:"expected_failure,omitempty"` // An exact match, or a pass with an active expected-failure declaration.
	Exception       *ScenarioException `json:"exception,omitempty"`
	SkippedChecks   []SkippedCheck     `json:"skipped_checks,omitempty"`
	Error           string             `json:"error,omitempty"`
	DurationMS      int64              `json:"duration_ms"`
	EvidenceDir     string             `json:"evidence_dir,omitempty"`
}

// SuiteCounts tallies selected scenarios by terminal outcome.
type SuiteCounts struct {
	Selected        int `json:"selected"`
	Executed        int `json:"executed"`
	Missing         int `json:"missing"`
	Passed          int `json:"passed"`
	Skipped         int `json:"skipped"`
	Failed          int `json:"failed"`
	ExpectedFailure int `json:"expected_failure"`
	UnexpectedPass  int `json:"unexpected_pass"`
}

// SuiteReport summarizes one suite invocation and is written to summary.json
// without any sensitive credentials.
type SuiteReport struct {
	RunID       string           `json:"run_id"`
	StartedAt   string           `json:"started_at"`
	FinishedAt  string           `json:"finished_at"`
	DurationMS  int64            `json:"duration_ms"`
	BuildMS     int64            `json:"build_ms,omitempty"`
	EnvSetupMS  int64            `json:"env_setup_ms,omitempty"`
	Passed      bool             `json:"passed"`
	Canceled    bool             `json:"canceled,omitempty"`
	Error       string           `json:"error,omitempty"`
	EvidenceDir string           `json:"evidence_dir"`
	Environment *EnvInfo         `json:"environment,omitempty"`
	Counts      SuiteCounts      `json:"counts"`
	SelectedIDs []string         `json:"selected_ids,omitempty"`
	MissingIDs  []string         `json:"missing_ids,omitempty"`
	Scenarios   []ScenarioResult `json:"scenarios"`

	cleanupFailed bool
}

// SuiteRunner orchestrates one E2E suite invocation: validating selection,
// building JenkTui once, starting one owned disposable Jenkins environment,
// running selected scenarios sequentially, and tearing down only owned state.
type SuiteRunner struct {
	registry *Registry
	cfg      SuiteConfig
}

// NewSuiteRunner constructs a SuiteRunner over registry and cfg.
func NewSuiteRunner(registry *Registry, cfg SuiteConfig) *SuiteRunner {
	return &SuiteRunner{
		registry: registry,
		cfg:      cfg,
	}
}

// Run executes the configured suite lifecycle and always tears down owned
// resources on success, startup failure, assertion failure, or cancellation.
func (r *SuiteRunner) Run(ctx context.Context) (report SuiteReport, retErr error) {
	started := time.Now().UTC()
	out := r.cfg.Stdout
	if out == nil {
		out = io.Discard
	}
	errOut := r.cfg.Stderr
	if errOut == nil {
		errOut = io.Discard
	}

	if r.registry == nil {
		return SuiteReport{}, errors.New("scenario registry is nil")
	}

	// Step 1: Resolve and validate selection BEFORE touching Go build or Docker.
	selected, err := r.registry.Select(r.cfg.Selection)
	if err != nil {
		return SuiteReport{}, err
	}
	for _, sc := range selected {
		if err := sc.validateException(started); err != nil {
			return SuiteReport{}, err
		}
	}
	firstRunnable := slices.IndexFunc(selected, func(sc Scenario) bool { return !sc.skips() })

	runID := r.cfg.RunID
	if runID == "" {
		runID, err = newSuiteRunID()
		if err != nil {
			return SuiteReport{}, err
		}
	} else if !suiteRunIDPattern.MatchString(runID) {
		return SuiteReport{}, fmt.Errorf("invalid run ID %q: must match %s", runID, suiteRunIDPattern.String())
	}

	stateRoot := r.cfg.StateRoot
	if stateRoot == "" {
		stateRoot = filepath.Join(os.TempDir(), "jenktui-e2e")
	}
	evidRoot := r.cfg.EvidenceRoot
	if evidRoot == "" {
		if r.cfg.RepoRoot != "" {
			evidRoot = filepath.Join(r.cfg.RepoRoot, "dist", "e2e")
		} else {
			evidRoot = filepath.Join(stateRoot, "evidence")
		}
	}

	suiteStateDir := filepath.Join(stateRoot, runID)
	suiteEvidDir := filepath.Join(evidRoot, runID)

	report = SuiteReport{
		RunID:       runID,
		StartedAt:   started.Format(time.RFC3339),
		EvidenceDir: suiteEvidDir,
	}

	if err := ctx.Err(); err != nil {
		report.Canceled = true
		report.Error = err.Error()
		report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		report.DurationMS = time.Since(started).Milliseconds()
		return report, err
	}

	if err := os.MkdirAll(suiteStateDir, 0o700); err != nil {
		return report, fmt.Errorf("creating suite state dir: %w", err)
	}
	if err := os.MkdirAll(suiteEvidDir, 0o700); err != nil {
		_ = os.RemoveAll(suiteStateDir)
		return report, fmt.Errorf("creating suite evidence dir: %w", err)
	}

	builder := r.cfg.Builder
	if builder == nil {
		builder = driver.BuildBinary
	}
	envBackend := r.cfg.Env
	if envBackend == nil {
		envBackend = NewSmokeCLIBackend()
	}
	executor := r.cfg.Executor
	if executor == nil {
		executor = newIsolatedScenarioExecutor(r.cfg.SessionFactory)
	}

	port := r.cfg.Port
	if port == 0 && firstRunnable >= 0 {
		port, err = allocateLoopbackPort(ctx)
		if err != nil {
			_ = os.RemoveAll(suiteStateDir)
			return report, err
		}
	} else if protectedDevPorts[port] {
		_ = os.RemoveAll(suiteStateDir)
		return report, fmt.Errorf("refusing protected developer port %d", port)
	}

	timeout := r.cfg.Timeout
	if timeout <= 0 {
		timeout = defaultSuiteTimeout
	}
	pollInterval := r.cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}

	envAttempted := false
	var envToken string
	defer func() {
		// Always tear down owned resources even when ctx was cancelled.
		teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultTeardownWindow)
		defer cancel()

		var errs []error
		if envAttempted {
			fmt.Fprintf(out, "e2e: tearing down owned Jenkins instance %s...\n", runID)
			if err := envBackend.Down(teardownCtx, runID, r.cfg.RepoRoot, out, errOut); err != nil {
				errs = append(errs, fmt.Errorf("environment teardown: %w", err))
			}
		}
		if filepath.Dir(suiteStateDir) == filepath.Clean(stateRoot) {
			if err := os.RemoveAll(suiteStateDir); err != nil {
				errs = append(errs, fmt.Errorf("removing suite state dir %s: %w", suiteStateDir, err))
			}
		}
		if cleanupErr := errors.Join(errs...); cleanupErr != nil {
			report.cleanupFailed = true
			retErr = errors.Join(retErr, cleanupErr)
			report.Passed = false
			report.Error = retErr.Error()
		}
		report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		report.DurationMS = time.Since(started).Milliseconds()
		report.Counts, report.SelectedIDs, report.MissingIDs = computeSuiteCounts(selected, report.Scenarios)
		writeSummaryFile(suiteEvidDir, report)
		if leakErr := verifyNoSensitiveEvidence(suiteEvidDir, envToken); leakErr != nil {
			report.cleanupFailed = true
			retErr = errors.Join(retErr, leakErr)
			report.Passed = false
			report.Error = retErr.Error()
			writeSummaryFile(suiteEvidDir, report)
		} else if retErr != nil && r.cfg.FailureOutput != "" {
			if err := exportFailureBundles(suiteEvidDir, r.cfg.FailureOutput, report.Scenarios, envToken); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("exporting failure bundles: %w", err))
				report.Error = retErr.Error()
				writeSummaryFile(suiteEvidDir, report)
			}
		}
	}()

	recordSkip := func(sc Scenario) {
		report.Scenarios = append(report.Scenarios, ScenarioResult{
			ID: sc.ID, Suite: sc.Suite, Routes: slices.Clone(sc.Routes), Skipped: true, Exception: sc.Exception,
		})
		fmt.Fprintf(out, "e2e: skipped %s (%s): %s\n", sc.ID, sc.Exception.Issue, sc.Exception.Reason)
	}
	if firstRunnable < 0 {
		for _, sc := range selected {
			if err := ctx.Err(); err != nil {
				return finalizeReport(report, ctx, err)
			}
			recordSkip(sc)
		}
		return finalizeReport(report, ctx, nil)
	}

	// Step 2: Build JenkTui once into suite-owned state.
	fmt.Fprintf(out, "e2e: building JenkTui once for run %s...\n", runID)
	buildStarted := time.Now()
	binOut := filepath.Join(suiteStateDir, "bin", "jenktui")
	binPath, err := builder(ctx, r.cfg.RepoRoot, binOut)
	report.BuildMS = time.Since(buildStarted).Milliseconds()
	if err != nil {
		return finalizeReport(report, ctx, fmt.Errorf("build failed: %w", err))
	}

	if err := ctx.Err(); err != nil {
		return finalizeReport(report, ctx, err)
	}

	// Step 3: Start ONE owned disposable Jenkins and prepare the seed profile once.
	seedProfile := selected[firstRunnable].SeedProfile
	envOpts := EnvStartOptions{
		InstanceID:    runID,
		Port:          port,
		Image:         r.cfg.Image,
		SeedProfile:   seedProfile,
		Timeout:       timeout,
		PollInterval:  pollInterval,
		Fresh:         true,
		ProvenanceOut: filepath.Join(suiteEvidDir, "provenance.json"),
		RepoRoot:      r.cfg.RepoRoot,
		StateDir:      filepath.Join(suiteStateDir, "env"),
		Stdout:        out,
		Stderr:        errOut,
	}

	fmt.Fprintf(out, "e2e: starting owned Jenkins (%s) on 127.0.0.1:%d with seed profile %q...\n", runID, port, seedProfile)
	envAttempted = true
	envStarted := time.Now()
	envInfo, err := envBackend.Start(ctx, envOpts)
	envElapsed := time.Since(envStarted)
	report.EnvSetupMS = envElapsed.Milliseconds()
	fmt.Fprintf(out, "e2e: cold Jenkins startup and fixture preparation: %s\n", envElapsed.Round(time.Millisecond))
	if err != nil {
		return finalizeReport(report, ctx, fmt.Errorf("environment startup failed: %w", err))
	}
	envCopy := envInfo
	envToken = envInfo.Token
	report.Environment = &envCopy

	// Step 4: Run selected scenarios sequentially.
	var runErrs []error
	for i, sc := range selected {
		if err := ctx.Err(); err != nil {
			runErrs = append(runErrs, err)
			break
		}
		if sc.skips() {
			recordSkip(sc)
			continue
		}
		fmt.Fprintf(out, "e2e: [%d/%d] running scenario %s...\n", i+1, len(selected), sc.ID)
		res := executor(ctx, ScenarioExecRequest{
			SuiteRunID:      runID,
			Index:           i + 1,
			Scenario:        sc,
			Env:             envInfo,
			EnvStartOptions: envOpts,
			EnvBackend:      envBackend,
			BinaryPath:      binPath,
			SuiteStateDir:   suiteStateDir,
			SuiteEvidDir:    suiteEvidDir,
			RepoRoot:        r.cfg.RepoRoot,
			CommandArgs:     slices.Clone(r.cfg.CommandArgs),
			FailFast:        r.cfg.FailFast,
			Stdout:          out,
			Stderr:          errOut,
		})
		res.Routes = slices.Clone(sc.Routes)
		res.Exception = sc.Exception
		res.Skipped = false
		hasExpectation := sc.Exception != nil && sc.Exception.Failure != nil
		res.ExpectedFailure = hasExpectation && (res.Passed || res.ExpectedFailure)
		if res.Passed && hasExpectation {
			res.Error = fmt.Sprintf("expected check %q to fail (%s); remove or update the stale exception", sc.Exception.Failure.Check, sc.Exception.Issue)
		}
		report.Scenarios = append(report.Scenarios, res)
		status := res.status()
		switch status {
		case coverageExpectedFailure:
			fmt.Fprintf(out, "e2e: %s %s (%dms, %s; expires %s)\n", status, sc.ID, res.DurationMS, sc.Exception.Issue, sc.Exception.Expires)
		case coveragePassed:
			if len(res.SkippedChecks) > 0 {
				var labels []string
				for _, skip := range res.SkippedChecks {
					labels = append(labels, fmt.Sprintf("%s %s", skip.Check, skip.Issue))
				}
				fmt.Fprintf(out, "e2e: %s %s (%dms; skipped checks: %s)\n", status, sc.ID, res.DurationMS, strings.Join(labels, ", "))
			} else {
				fmt.Fprintf(out, "e2e: %s %s (%dms)\n", status, sc.ID, res.DurationMS)
			}
		default:
			fmt.Fprintf(errOut, "e2e: %s %s (%dms): %s\n", status, sc.ID, res.DurationMS, res.Error)
			runErrs = append(runErrs, fmt.Errorf("scenario %s: %s: %s", sc.ID, status, res.Error))
		}
		if r.cfg.FailFast && len(runErrs) > 0 {
			break
		}
	}

	return finalizeReport(report, ctx, errors.Join(runErrs...))
}

func finalizeReport(report SuiteReport, ctx context.Context, runErr error) (SuiteReport, error) {
	if errors.Is(runErr, context.Canceled) || ctx.Err() != nil {
		report.Canceled = true
	}
	if runErr != nil {
		report.Error = runErr.Error()
		report.Passed = false
	} else {
		report.Passed = true
	}
	return report, runErr
}

func computeSuiteCounts(selected []Scenario, results []ScenarioResult) (SuiteCounts, []string, []string) {
	selectedIDs := make([]string, len(selected))
	for i, sc := range selected {
		selectedIDs[i] = sc.ID
	}
	seen := make(map[string]bool, len(results))
	var counts SuiteCounts
	counts.Selected = len(selected)
	for _, res := range results {
		seen[res.ID] = true
		switch res.status() {
		case coveragePassed:
			counts.Passed++
			counts.Executed++
		case coverageSkipped:
			counts.Skipped++
		case coverageExpectedFailure:
			counts.ExpectedFailure++
			counts.Executed++
		case coverageUnexpectedPass:
			counts.UnexpectedPass++
			counts.Executed++
		default:
			counts.Failed++
			counts.Executed++
		}
	}
	var missingIDs []string
	for _, id := range selectedIDs {
		if !seen[id] {
			missingIDs = append(missingIDs, id)
		}
	}
	counts.Missing = len(missingIDs)
	return counts, selectedIDs, missingIDs
}

func writeSummaryFile(evidDir string, report SuiteReport) {
	if evidDir == "" {
		return
	}
	if data, err := json.MarshalIndent(report, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(evidDir, "summary.json"), append(data, '\n'), 0o644)
	}
}

// newSuiteRunID generates a unique lowercase ID matching dev/smoke's strict
// ^[a-z0-9][a-z0-9_-]{0,31}$ pattern and keeping tmux socket paths compact.
func newSuiteRunID() (string, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generating run id: %w", err)
	}
	// Format: e2e-MMDDHHMM-<8hex> (21 chars, well within 32-char smoke limit).
	return fmt.Sprintf("e2e-%s-%s", time.Now().UTC().Format("01021504"), hex.EncodeToString(raw[:])), nil
}

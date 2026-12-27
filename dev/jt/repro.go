package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	reproUsage = "jt repro --repo OWNER/REPO --run ID [--attempt N] --rev SHA [--scenario ID] [--artifact ID] [--archive PATH] [--output DIR] [--trust-pr-code] [--allow-mismatch] [--dry-run] [--format text|json]"
	// reproCancelGrace exceeds dev/e2e's 45s defaultTeardownWindow with headroom
	// so Docker/volume/tmux teardown can finish before SIGKILL escalation.
	reproCancelGrace = 60 * time.Second
)

// ReplayStepSummary mirrors the original/observed step metadata in ATM-49 replay.json.
type ReplayStepSummary struct {
	Step    string `json:"step"`
	Outcome string `json:"outcome"`
	Signal  string `json:"signal,omitempty"`
}

// ReplayResult captures the relevant fields of ATM-49 replay.json.
type ReplayResult struct {
	Version       int               `json:"version"`
	Verdict       string            `json:"verdict"`
	Step          string            `json:"step"`
	Reason        string            `json:"reason"`
	Scenario      string            `json:"scenario"`
	OriginalSeq   int               `json:"original_failed_event"`
	Original      ReplayStepSummary `json:"original_failure"`
	RunID         string            `json:"run_id,omitempty"`
	ScenarioRunID string            `json:"scenario_run_id,omitempty"`
	Evidence      string            `json:"evidence,omitempty"`
}

// StepComparison summarizes whether local replay failed at the same step as CI.
type StepComparison struct {
	OriginalSeq  int    `json:"original_seq,omitempty"`
	OriginalStep string `json:"original_step,omitempty"`
	ReplayStep   string `json:"replay_step,omitempty"`
	SameStep     bool   `json:"same_step"`
	Verdict      string `json:"verdict"`
}

// ReproReport is written to <output>/repro-report.json and summarizes one CI reproduction.
type ReproReport struct {
	Ref               ReproRef          `json:"ref"`
	Resolved          *ResolvedArtifact `json:"resolved,omitempty"`
	ArchiveSource     string            `json:"archive_source"`
	Scenario          string            `json:"scenario"`
	BundleID          string            `json:"bundle_id"`
	TrustApproved     bool              `json:"trust_approved"`
	DryRun            bool              `json:"dry_run"`
	Identity          IdentityReport    `json:"identity"`
	Replay            *ReplayResult     `json:"replay,omitempty"`
	StepComparison    *StepComparison   `json:"step_comparison,omitempty"`
	CIBundleDir       string            `json:"ci_bundle_dir"`
	ReplayEvidenceDir string            `json:"replay_evidence_dir,omitempty"`
	CleanupError      string            `json:"cleanup_error,omitempty"`
}

// ReplayRunner executes ATM-49 replay inside an isolated checkout.
type ReplayRunner func(ctx context.Context, checkoutDir, ciBundleDir, replayOutDir string, env []string) (ReplayResult, error)

type reproDeps struct {
	source         ArtifactSource
	now            func() time.Time
	repoRoot       string
	stateParent    string
	localIdentity  func(ref ReproRef) LocalIdentity
	replay         ReplayRunner
	createWorktree bool
}

func defaultReproDeps() reproDeps {
	return reproDeps{
		source: GHArtifactSource{},
		now:    time.Now,
		localIdentity: func(ReproRef) LocalIdentity {
			return LocalIdentity{
				Term:      os.Getenv("TERM"),
				ColorTerm: os.Getenv("COLORTERM"),
			}
		},
		replay:         defaultReplayRunner,
		createWorktree: true,
	}
}

func cmdRepro(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runRepro(ctx, args, defaultReproDeps(), stdout, stderr)
}

func runRepro(ctx context.Context, args []string, deps reproDeps, stdout, _ io.Writer) error {
	if len(args) > 0 && (isHelp(args[0]) || isHelp(args[len(args)-1])) {
		fmt.Fprint(stdout, helpRepro)
		return nil
	}
	fs := flag.NewFlagSet("repro", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		repo          = fs.String("repo", "", "GitHub repository OWNER/REPO")
		runID         = fs.Int64("run", 0, "GitHub Actions workflow run ID")
		attempt       = fs.Int("attempt", 1, "GitHub Actions run attempt")
		rev           = fs.String("rev", "", "Full 40-character lowercase git commit SHA")
		scenario      = fs.String("scenario", "", "Scenario ID to disambiguate multi-bundle archives")
		artifactID    = fs.Int64("artifact", 0, "Artifact ID to disambiguate multi-artifact runs")
		archivePath   = fs.String("archive", "", "Local failure-bundle zip archive (skips GitHub API)")
		outputDir     = fs.String("output", "", "Directory to preserve both evidence sets and repro-report.json")
		trustPR       = fs.Bool("trust-pr-code", false, "Explicitly approve building and running untrusted PR code")
		allowMismatch = fs.Bool("allow-mismatch", false, "Proceed with replay despite identity mismatches")
		dryRun        = fs.Bool("dry-run", false, "Validate, extract, and check identity without running PR code")
		format        = fs.String("format", "text", "Output format: text or json")
	)
	if err := fs.Parse(args); err != nil {
		return usageErr(err.Error(), reproUsage)
	}
	if fs.NArg() != 0 {
		return usageErr(fmt.Sprintf("unexpected positional arguments: %v", fs.Args()), reproUsage)
	}
	if *format != "text" && *format != "json" {
		return usageErr("format must be text or json", reproUsage)
	}

	ref := ReproRef{
		Repo:       strings.TrimSpace(*repo),
		RunID:      *runID,
		Attempt:    *attempt,
		Revision:   strings.TrimSpace(*rev),
		ScenarioID: strings.TrimSpace(*scenario),
		ArtifactID: *artifactID,
	}
	if err := ref.Validate(); err != nil {
		return usageErr(err.Error(), reproUsage)
	}

	// Trust gate runs before any build or execution of untrusted PR code.
	if !*dryRun {
		if err := RequireTrustApproval(*trustPR, ref); err != nil {
			return err
		}
	}

	nowFn := deps.now
	if nowFn == nil {
		nowFn = time.Now
	}

	repoRoot := deps.repoRoot
	if repoRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("determine working directory: %w", err)
		}
		repoRoot = cwd
	}
	outDir := *outputDir
	if outDir == "" {
		outDir = filepath.Join(repoRoot, "dist", "ci-repro", fmt.Sprintf("run-%d-a%d-%s", ref.RunID, ref.Attempt, ref.Revision[:8]))
	}
	stateParent := deps.stateParent
	if stateParent == "" {
		stateParent = os.TempDir()
	}

	var (
		archiveBytes []byte
		resolved     *ResolvedArtifact
		sourceLabel  string
		err          error
	)
	if *archivePath != "" {
		info, statErr := os.Stat(*archivePath)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() > MaxReproArchiveBytes {
			return fmt.Errorf("archive %q is missing, not a regular file, or exceeds %d bytes", *archivePath, MaxReproArchiveBytes)
		}
		archiveBytes, err = os.ReadFile(*archivePath)
		if err != nil {
			return fmt.Errorf("read archive %q: %w", *archivePath, err)
		}
		sourceLabel = "local-archive"
	} else {
		res, resErr := ResolveFailure(ctx, deps.source, ref, nowFn())
		if resErr != nil {
			return resErr
		}
		resolved = &res
		archiveBytes, err = deps.source.DownloadArtifact(ctx, ref, res.Artifact)
		if err != nil {
			return fmt.Errorf("download artifact %q (id=%d): %w", res.Artifact.Name, res.Artifact.ID, err)
		}
		sourceLabel = "github-actions"
	}

	if !*dryRun {
		sweepStaleState(ctx, repoRoot, stateParent, deps.createWorktree)
	}
	ws, err := CreateIsolatedWorkspace(ctx, repoRoot, outDir, stateParent, ref.Revision, !*dryRun && deps.createWorktree)
	if err != nil {
		return err
	}
	defer func() { _ = cleanupWorkspace(ws) }()

	extracted, err := ValidateAndExtractArchive(archiveBytes, ws.CIBundleDir, ref)
	if err != nil {
		return err
	}

	localID := LocalIdentity{}
	if deps.localIdentity != nil {
		localID = deps.localIdentity(ref)
	}
	if localID.Revision == "" && ws.CheckoutDir != "" {
		if out, revErr := exec.CommandContext(ctx, "git", "-C", ws.CheckoutDir, "rev-parse", "HEAD").Output(); revErr == nil {
			localID.Revision = strings.TrimSpace(string(out))
		}
	}
	idReport := CheckIdentity(extracted.Manifest, ref, localID)

	report := ReproReport{
		Ref:           ref,
		Resolved:      resolved,
		ArchiveSource: sourceLabel,
		Scenario:      extracted.Manifest.Scenario.ID,
		BundleID:      extracted.Manifest.BundleID,
		TrustApproved: *trustPR,
		DryRun:        *dryRun,
		Identity:      idReport,
		CIBundleDir:   ws.CIBundleDir,
	}

	if *dryRun {
		if err := writeReproReport(outDir, report); err != nil {
			return err
		}
		return printReproSummary(stdout, *format, outDir, report)
	}

	if !idReport.Exact && !*allowMismatch {
		_ = writeReproReport(outDir, report)
		return fmt.Errorf("identity mismatch prevents exact reproduction (see %s); re-run with --allow-mismatch to proceed anyway", filepath.Join(outDir, "repro-report.json"))
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	runner := deps.replay
	if runner == nil {
		runner = defaultReplayRunner
	}
	replayRes, replayErr := runner(ctx, ws.CheckoutDir, ws.CIBundleDir, ws.ReplayDir, ws.DisposableEnv(os.Environ()))
	report.Replay = &replayRes
	report.ReplayEvidenceDir = ws.ReplayDir
	report.StepComparison = compareSteps(extracted.Manifest, replayRes)

	if cerr := cleanupWorkspace(ws); cerr != nil {
		report.CleanupError = cerr.Error()
	}
	if werr := writeReproReport(outDir, report); werr != nil {
		return werr
	}
	if ctx.Err() == nil && !errors.Is(replayErr, context.Canceled) && !errors.Is(replayErr, context.DeadlineExceeded) && isFinalReplayVerdict(replayRes.Verdict) {
		if err := markReproComplete(outDir); err != nil {
			if replayErr != nil {
				return errors.Join(replayErr, err)
			}
			return err
		}
	}
	if err := printReproSummary(stdout, *format, outDir, report); err != nil {
		return err
	}
	if replayErr != nil {
		return replayErr
	}
	return nil
}

func isFinalReplayVerdict(verdict string) bool {
	switch verdict {
	case "reproduced", "not reproduced", "divergent failure":
		return true
	default:
		return false
	}
}

func compareSteps(m ReproManifest, replay ReplayResult) *StepComparison {
	cmp := &StepComparison{
		ReplayStep: replay.Step,
		Verdict:    replay.Verdict,
	}
	if m.FailedStep != nil {
		cmp.OriginalSeq = m.FailedStep.Seq
		cmp.OriginalStep = m.FailedStep.Name
	}
	if replay.Original.Step != "" {
		cmp.OriginalStep = replay.Original.Step
	}
	if replay.Verdict == "reproduced" && cmp.ReplayStep != "" {
		cmp.SameStep = true
	}
	return cmp
}

func writeReproReport(outDir string, report ReproReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal repro report: %w", err)
	}
	return os.WriteFile(filepath.Join(outDir, "repro-report.json"), append(data, '\n'), 0o600)
}

func printReproSummary(w io.Writer, format, outDir string, report ReproReport) error {
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	fmt.Fprintf(w, "CI repro: %s run=%d attempt=%d rev=%s scenario=%s\n",
		report.Ref.Repo, report.Ref.RunID, report.Ref.Attempt, report.Ref.Revision[:8], report.Scenario)
	fmt.Fprintf(w, "Identity exact: %t (%d mismatch/unrecorded/unverified)\n", report.Identity.Exact, len(report.Identity.Mismatches))
	for _, mm := range report.Identity.Mismatches {
		fmt.Fprintf(w, "  - [%s] %s: recorded=%q local=%q (%s)\n", mm.Severity, mm.Field, mm.Recorded, mm.Local, mm.Reason)
	}
	for _, note := range report.Identity.Notes {
		fmt.Fprintf(w, "  note: %s\n", note)
	}
	if report.DryRun {
		fmt.Fprintf(w, "Dry run complete; report: %s\n", filepath.Join(outDir, "repro-report.json"))
		return nil
	}
	if report.Replay != nil {
		fmt.Fprintf(w, "Replay verdict: %s at %s (%s)\n", report.Replay.Verdict, report.Replay.Step, report.Replay.Reason)
	}
	fmt.Fprintf(w, "CI evidence: %s\n", report.CIBundleDir)
	fmt.Fprintf(w, "Replay evidence: %s\n", report.ReplayEvidenceDir)
	fmt.Fprintf(w, "Report: %s\n", filepath.Join(outDir, "repro-report.json"))
	return nil
}

func cleanupWorkspace(ws *IsolatedWorkspace) error {
	// Cleanup uses a detached context so handled interrupts still release resources.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return ws.Cleanup(cleanupCtx)
}

func defaultReplayRunner(ctx context.Context, checkoutDir, ciBundleDir, replayOutDir string, env []string) (ReplayResult, error) {
	cmd, stop := newProcessGroupCmd(ctx, "go", "run", "./dev/e2e", "-replay", ciBundleDir)
	defer stop()
	cmd.Dir = checkoutDir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	// Locate replay.json emitted by ATM-49 runner and preserve it in replayOutDir.
	pattern := filepath.Join(checkoutDir, "dist", "e2e-replay", "replay-*", "replay.json")
	matches, _ := filepath.Glob(pattern)
	if len(matches) == 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if runErr != nil {
			return ReplayResult{Verdict: "unmet precondition", Step: "setup", Reason: msg}, fmt.Errorf("replay failed before producing replay.json: %w", runErr)
		}
		return ReplayResult{Verdict: "unmet precondition", Step: "setup", Reason: "replay.json not found"}, errors.New("replay produced no replay.json")
	}
	latest := matches[len(matches)-1]
	raw, err := os.ReadFile(latest)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("read replay.json: %w", err)
	}
	var res ReplayResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ReplayResult{}, fmt.Errorf("parse replay.json: %w", err)
	}
	if err := preserveReplayDir(filepath.Dir(latest), replayOutDir); err != nil {
		return res, fmt.Errorf("preserve replay evidence: %w", err)
	}
	return res, runErr
}

// preserveReplayDir copies all regular files from srcDir into dstDir,
// preserving subdirectory layout while skipping symlinks and special files.
func preserveReplayDir(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstDir, 0o700)
		}
		target := filepath.Join(dstDir, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}

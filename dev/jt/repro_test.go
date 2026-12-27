package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeControlledFailureArchive(t *testing.T, scenarioID, rev string) string {
	t.Helper()
	events := []byte("[]")
	manifest := makeTestManifestJSON(t, scenarioID, rev, map[string][]byte{"events.json": events})
	data := makeZip(t, map[string][]byte{
		"01-replay/failure-bundle/manifest.json": manifest,
		"01-replay/failure-bundle/events.json":   events,
		"01-replay/failure-bundle/summary.md":    []byte("# controlled CI failure\n"),
	})
	archive := filepath.Join(t.TempDir(), "terminal-e2e-failure.zip")
	if err := os.WriteFile(archive, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestCmdReproDryRunAndTrustGate(t *testing.T) {
	ref := makeTestRef()
	archive := writeControlledFailureArchive(t, "replay-build-navigation", ref.Revision)
	outDir := filepath.Join(t.TempDir(), "out")
	deps := reproDeps{
		now:            func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
		repoRoot:       t.TempDir(),
		stateParent:    t.TempDir(),
		createWorktree: false,
		localIdentity: func(r ReproRef) LocalIdentity {
			return LocalIdentity{
				Revision:      r.Revision,
				Image:         "docker-jenkins-lts:latest",
				JenkinsVer:    "2.492.1",
				FixtureDigest: strings.Repeat("a", 64),
				Cols:          160,
				Rows:          45,
				Term:          "xterm-256color",
				ColorTerm:     "truecolor",
			}
		},
	}

	// Without --trust-pr-code and without --dry-run: rejected before running anything.
	var stdout, stderr bytes.Buffer
	err := runRepro(context.Background(), []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", ref.Revision,
		"--archive", archive, "--output", outDir,
	}, deps, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--trust-pr-code") {
		t.Fatalf("expected trust gate error, got %v", err)
	}

	// With --dry-run: succeeds without --trust-pr-code and preserves CI bundle.
	stdout.Reset()
	err = runRepro(context.Background(), []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", ref.Revision,
		"--archive", archive, "--output", outDir, "--dry-run", "--format", "json",
	}, deps, &stdout, &stderr)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	var report ReproReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid json output: %v (%s)", err, stdout.String())
	}
	if !report.DryRun || report.Identity.Exact {
		t.Fatalf("expected dry-run with Exact=false (unverified v1 plugins), got %+v", report)
	}
	if _, err := os.Stat(filepath.Join(outDir, "ci-bundle", "manifest.json")); err != nil {
		t.Fatalf("ci-bundle not preserved: %v", err)
	}
}

func TestCmdReproControlledFailureReplayComparison(t *testing.T) {
	ref := makeTestRef()
	archive := writeControlledFailureArchive(t, "replay-build-navigation", ref.Revision)
	outDir := filepath.Join(t.TempDir(), "out")
	called := false

	deps := reproDeps{
		now:            func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
		repoRoot:       t.TempDir(),
		stateParent:    t.TempDir(),
		createWorktree: false,
		localIdentity: func(r ReproRef) LocalIdentity {
			return LocalIdentity{
				Revision:      r.Revision,
				Image:         "docker-jenkins-lts:latest",
				JenkinsVer:    "2.492.1",
				FixtureDigest: strings.Repeat("a", 64),
				Cols:          160,
				Rows:          45,
				Term:          "xterm-256color",
				ColorTerm:     "truecolor",
			}
		},
		replay: func(_ context.Context, _, ciBundleDir, replayOutDir string, _ []string) (ReplayResult, error) {
			called = true
			if _, err := os.Stat(filepath.Join(ciBundleDir, "manifest.json")); err != nil {
				t.Fatalf("replay received missing ci bundle: %v", err)
			}
			if err := os.WriteFile(filepath.Join(replayOutDir, "replay.json"), []byte(`{"verdict":"reproduced"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return ReplayResult{
				Version:     1,
				Verdict:     "reproduced",
				Step:        "build-header",
				Reason:      "the same step failed with the same observation class",
				Scenario:    "replay-build-navigation",
				OriginalSeq: 3,
				Original:    ReplayStepSummary{Step: "build-header", Outcome: "failed", Signal: "mismatch"},
			}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	err := runRepro(context.Background(), []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", ref.Revision,
		"--archive", archive, "--output", outDir, "--trust-pr-code", "--allow-mismatch",
	}, deps, &stdout, &stderr)
	if err != nil {
		t.Fatalf("repro failed: %v", err)
	}
	if !called {
		t.Fatal("expected replay runner to be called")
	}
	if !strings.Contains(stdout.String(), "Replay verdict: reproduced at build-header") {
		t.Fatalf("unexpected summary:\n%s", stdout.String())
	}
	// Verify both evidence sets and report are preserved.
	for _, p := range []string{
		filepath.Join(outDir, "ci-bundle", "manifest.json"),
		filepath.Join(outDir, "replay-evidence", "replay.json"),
		filepath.Join(outDir, "repro-report.json"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected preserved evidence %s: %v", p, err)
		}
	}
}

func TestCmdReproRefusesIdentityMismatchWithoutFlag(t *testing.T) {
	ref := makeTestRef()
	archive := writeControlledFailureArchive(t, "replay-build-navigation", ref.Revision)
	outDir := filepath.Join(t.TempDir(), "out")
	deps := reproDeps{
		now:            func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
		repoRoot:       t.TempDir(),
		stateParent:    t.TempDir(),
		createWorktree: false,
		localIdentity: func(r ReproRef) LocalIdentity {
			return LocalIdentity{Revision: r.Revision, Image: "different:tag"}
		},
		replay: func(context.Context, string, string, string, []string) (ReplayResult, error) {
			t.Fatal("replay must not run on identity mismatch without --allow-mismatch")
			return ReplayResult{}, nil
		},
	}
	var stdout, stderr bytes.Buffer
	err := runRepro(context.Background(), []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", ref.Revision,
		"--archive", archive, "--output", outDir, "--trust-pr-code",
	}, deps, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("expected identity mismatch error, got %v", err)
	}
}

func TestPreserveReplayDirCopiesAllFilesAndSubdirs(t *testing.T) {
	src := filepath.Join(t.TempDir(), "replay-20261226-120000")
	dst := filepath.Join(t.TempDir(), "replay-evidence")

	want := map[string]string{
		"replay.json":                `{"verdict":"reproduced","step":"build-header"}`,
		"after.ansi":                 "\x1b[32mOK\x1b[0m\n",
		"failure-bundle/summary.md":  "# replay failure\n",
		"failure-bundle/events.json": `[{"seq":1}]`,
	}
	for rel, content := range want {
		full := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Symlinks must be skipped rather than copied out.
	if err := os.Symlink(filepath.Join(src, "replay.json"), filepath.Join(src, "link.json")); err != nil {
		t.Fatal(err)
	}

	if err := preserveReplayDir(src, dst); err != nil {
		t.Fatalf("preserveReplayDir failed: %v", err)
	}
	for rel, content := range want {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing preserved file %s: %v", rel, err)
		}
		if string(got) != content {
			t.Fatalf("file %s content = %q, want %q", rel, got, content)
		}
	}
	if _, err := os.Lstat(filepath.Join(dst, "link.json")); !os.IsNotExist(err) {
		t.Fatalf("expected symlink to be skipped, got err=%v", err)
	}
}

func TestNewProcessGroupCmdKillsChildGroupOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := newProcessGroupCmd(ctx, "sh", "-c", "sleep 30 & echo $!; wait")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read child pid: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q: %v", line, err)
	}

	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected cancelled command to return an error")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived process-group cancellation", childPID)
}

func TestCmdReproRetryFlowsWithSameDefaultOutputDir(t *testing.T) {
	ref := makeTestRef()
	validArchive := writeControlledFailureArchive(t, "replay-build-navigation", ref.Revision)
	badArchive := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(badArchive, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoRoot := t.TempDir()
	defaultOut := filepath.Join(repoRoot, "dist", "ci-repro", "run-42-a1-"+ref.Revision[:8])
	called := 0
	shouldCancel := false

	deps := reproDeps{
		now:            func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
		repoRoot:       repoRoot,
		stateParent:    t.TempDir(),
		createWorktree: false,
		localIdentity: func(r ReproRef) LocalIdentity {
			return LocalIdentity{Revision: r.Revision, Image: "different:tag"}
		},
		replay: func(_ context.Context, _, _, replayOutDir string, _ []string) (ReplayResult, error) {
			called++
			if shouldCancel {
				return ReplayResult{Verdict: "unmet precondition", Step: "setup"}, context.Canceled
			}
			if err := os.WriteFile(filepath.Join(replayOutDir, "replay.json"), []byte(`{"verdict":"reproduced"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return ReplayResult{Verdict: "reproduced", Step: "build-header"}, nil
		},
	}

	baseArgs := []string{"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", ref.Revision}
	run := func(extra ...string) error {
		var stdout, stderr bytes.Buffer
		return runRepro(context.Background(), append(append([]string{}, baseArgs...), extra...), deps, &stdout, &stderr)
	}

	// 1. Archive validation failure -> retry succeeds.
	if err := run("--archive", badArchive, "--dry-run"); err == nil {
		t.Fatal("expected archive validation failure")
	}

	// 2. --dry-run -> real run (after fixing archive) succeeds.
	if err := run("--archive", validArchive, "--dry-run"); err != nil {
		t.Fatalf("dry-run retry failed: %v", err)
	}

	// 3. Identity mismatch stop -> rerun with --allow-mismatch succeeds.
	if err := run("--archive", validArchive, "--trust-pr-code"); err == nil || !strings.Contains(err.Error(), "--allow-mismatch") {
		t.Fatalf("expected identity mismatch stop, got %v", err)
	}
	if called != 0 {
		t.Fatalf("replay should not have run before --allow-mismatch, called=%d", called)
	}

	// 4. Interrupted replay -> retry succeeds.
	shouldCancel = true
	if err := run("--archive", validArchive, "--trust-pr-code", "--allow-mismatch"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled replay error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(defaultOut, reproCompleteMarker)); !os.IsNotExist(err) {
		t.Fatalf("interrupted replay must not write %s", reproCompleteMarker)
	}

	// 5. Completed replay writes complete marker and refuses overwriting on rerun.
	shouldCancel = false
	if err := run("--archive", validArchive, "--trust-pr-code", "--allow-mismatch"); err != nil {
		t.Fatalf("retry after interrupt failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(defaultOut, reproCompleteMarker)); err != nil {
		t.Fatalf("expected %s after completed replay: %v", reproCompleteMarker, err)
	}
	if err := run("--archive", validArchive, "--trust-pr-code", "--allow-mismatch"); err == nil || !strings.Contains(err.Error(), "completed repro run") {
		t.Fatalf("expected completed run refusal, got %v", err)
	}
}

func TestCmdReproCancelCleansUpWorktreeAndState(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "file.txt")
	runGit("commit", "-m", "initial")
	sha := runGit("rev-parse", "HEAD")

	// Add an unrelated missing worktree and verify dry-run / sweep never prune it.
	unrelatedWT := filepath.Join(t.TempDir(), "user-other-wt")
	runGit("worktree", "add", "--detach", unrelatedWT, sha)
	if err := os.RemoveAll(unrelatedWT); err != nil {
		t.Fatal(err)
	}

	stateParent := t.TempDir()
	staleDir := filepath.Join(stateParent, "ci-repro-state-stale")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, reproStateMarker), []byte("jt-repro\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(staleDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	ref := makeTestRef()
	ref.Revision = sha
	archive := writeControlledFailureArchive(t, "replay-build-navigation", sha)
	outDir := filepath.Join(t.TempDir(), "out")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var seenCheckout, seenState string
	deps := reproDeps{
		now:            func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) },
		repoRoot:       repo,
		stateParent:    stateParent,
		createWorktree: true,
		localIdentity: func(r ReproRef) LocalIdentity {
			return LocalIdentity{Revision: r.Revision}
		},
		replay: func(rctx context.Context, checkoutDir, _, _ string, _ []string) (ReplayResult, error) {
			seenCheckout = checkoutDir
			seenState = filepath.Dir(checkoutDir)
			if _, err := os.Stat(checkoutDir); err != nil {
				t.Fatalf("expected checkout dir during replay: %v", err)
			}
			cancel()
			<-rctx.Done()
			return ReplayResult{Verdict: "unmet precondition", Step: "setup"}, rctx.Err()
		},
	}

	// --dry-run must NOT run the stale-state sweep.
	var stdout, stderr bytes.Buffer
	if err := runRepro(context.Background(), []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", sha,
		"--archive", archive, "--output", outDir, "--dry-run",
	}, deps, &stdout, &stderr); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if _, err := os.Stat(staleDir); err != nil {
		t.Fatalf("--dry-run must not sweep stale state dir: %v", err)
	}

	// Real run cancelled mid-replay must sweep stale owned state, clean up its
	// own worktree and state dir, leave user's unrelated worktree registration
	// alone, and not mark the output dir complete.
	stdout.Reset()
	err := runRepro(ctx, []string{
		"--repo", ref.Repo, "--run", "42", "--attempt", "1", "--rev", sha,
		"--archive", archive, "--output", outDir, "--trust-pr-code", "--allow-mismatch",
	}, deps, &stdout, &stderr)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if seenCheckout == "" || seenState == "" {
		t.Fatal("replay runner was not invoked")
	}
	if _, err := os.Stat(seenCheckout); !os.IsNotExist(err) {
		t.Fatalf("expected checkout dir %s to be removed after cancel, err=%v", seenCheckout, err)
	}
	if _, err := os.Stat(seenState); !os.IsNotExist(err) {
		t.Fatalf("expected state dir %s to be removed after cancel, err=%v", seenState, err)
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale jt-owned state dir %s to be swept on real run, err=%v", staleDir, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, reproCompleteMarker)); !os.IsNotExist(err) {
		t.Fatalf("cancelled run must not write %s", reproCompleteMarker)
	}
	wtList := runGit("worktree", "list", "--porcelain")
	if strings.Contains(wtList, seenCheckout) {
		t.Fatalf("cancelled checkout %s still registered in git worktree list:\n%s", seenCheckout, wtList)
	}
	if !strings.Contains(wtList, unrelatedWT) {
		t.Fatalf("sweep pruned unrelated user worktree %s:\n%s", unrelatedWT, wtList)
	}
}

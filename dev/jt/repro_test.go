package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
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

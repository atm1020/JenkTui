package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	_ "modernc.org/sqlite"
)

type bundleTestSession struct {
	*fakeDriverSession
	jenkinsFn func(path string) ([]byte, error)
	logTail   string
	logErr    error
	screenErr error
}

func (s *bundleTestSession) Jenkins(_ context.Context, path string) ([]byte, error) {
	if s.jenkinsFn != nil {
		return s.jenkinsFn(path)
	}
	return []byte(`{}`), nil
}

func (s *bundleTestSession) LogTail(_ int) (string, error) {
	if s.logErr != nil {
		return "", s.logErr
	}
	return s.logTail, nil
}

func (s *bundleTestSession) Screen(ctx context.Context) (string, error) {
	if s.screenErr != nil {
		return "", s.screenErr
	}
	return s.fakeDriverSession.Screen(ctx)
}

func (s *bundleTestSession) ScreenANSI(ctx context.Context) (string, error) {
	if s.screenErr != nil {
		return "", s.screenErr
	}
	return s.fakeDriverSession.ScreenANSI(ctx)
}

func TestCollectFailureBundleSanitizesAndExcludesUnsafeData(t *testing.T) {
	t.Parallel()

	const sentinelToken = "BUNDLE_SENTINEL_778899aabbcc"
	tmp := t.TempDir()
	cfg := driver.Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	fake := newFakeDriverSession(cfg, "col-run-01")
	if _, err := fake.Up(context.Background()); err != nil {
		t.Fatalf("fake.Up: %v", err)
	}
	// Replace fake dummy file with a real SQLite runs.db with allowlisted tables + sentinel value.
	_ = os.Remove(fake.DBPath())
	db, err := sql.Open("sqlite", fake.DBPath())
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE favorites (server_id TEXT, job_url TEXT, api_token TEXT)`,
		fmt.Sprintf(`INSERT INTO favorites VALUES ('local', 'http://127.0.0.1:18080/job/QA/job/smoke-tests', '%s')`, sentinelToken),
		`CREATE TABLE runs (server_id TEXT, job_url TEXT, build_number INT)`,
		`INSERT INTO runs VALUES ('local', 'http://127.0.0.1:18080/job/DevTeam/job/Frontend/job/mobile-app', 42)`,
	} {
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("db.Exec(%s): %v", stmt, err)
		}
	}
	_ = db.Close()

	// Write a non-allowlisted log file that MUST be omitted.
	logsDir := filepath.Join(fake.HomeDir(), ".local", "share", "JenkTui", "logs")
	if err := os.WriteFile(filepath.Join(logsDir, "secret-extra.log"), []byte("nope "+sentinelToken), 0o600); err != nil {
		t.Fatalf("write extra log: %v", err)
	}
	// Save before snap.
	fake.screen = "BEFORE_SCREEN\nServer http://127.0.0.1:18080\nadmin · Local │ home\n"
	if _, err := fake.Snap(context.Background(), "before"); err != nil {
		t.Fatalf("Snap before: %v", err)
	}
	// Mutate to failure screen containing sentinel token in ANSI.
	fake.screen = "\x1b[31mFAILURE_SCREEN " + sentinelToken + "\x1b[0m\nadmin · Local │ home\n"

	sess := &bundleTestSession{
		fakeDriverSession: fake,
		logTail:           "INFO Starting JenkTui\nWARN auth=" + sentinelToken + "\n",
		jenkinsFn: func(path string) ([]byte, error) {
			switch {
			case strings.HasPrefix(path, "/api/json"):
				return []byte(`{"mode":"NORMAL","numExecutors":2}`), nil
			case strings.HasPrefix(path, "/queue/api/json"):
				return []byte(`{"items":[{"id":7,"why":"waiting"}]}`), nil
			case strings.Contains(path, "mobile-app/api/json"):
				return []byte(`{"name":"mobile-app","lastBuild":{"number":42,"result":"FAILURE"}}`), nil
			case strings.Contains(path, "mobile-app/42/consoleText"):
				return []byte("line1\nline2 secret=" + sentinelToken + "\n"), nil
			case strings.Contains(path, "smoke-tests/api/json"):
				return nil, errors.New("GET /job/QA/job/smoke-tests/api/json: HTTP 404")
			default:
				return []byte(`{}`), nil
			}
		},
	}

	rec := driver.NewMemoryRecorder(50)
	rec.Record(driver.RecordedEvent{Kind: driver.EventPrecondition, Name: "verify_baseline", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "type", Input: "typed " + sentinelToken, Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAssert, Name: "assert", Expected: "Build #42 SUCCESS", Actual: "FAILURE", Outcome: driver.OutcomeFailed, Error: "assertion failed: saw " + sentinelToken})

	bundleDir := filepath.Join(fake.EvidenceDir(), BundleDirName)
	manifest, err := CollectFailureBundle(context.Background(), BundleCollectRequest{
		BundleDir:     bundleDir,
		Scenario:      Scenario{ID: "col-demo", RecipeID: "recipe-col-1", Suite: "smoke", SeedProfile: SeedProfileSmoke},
		SuiteRunID:    "e2e-col-suite",
		ScenarioRunID: "col-run-01",
		Index:         1,
		Env: EnvInfo{
			InstanceID:     "e2e-col-suite",
			JenkinsURL:     "http://127.0.0.1:18080",
			JenkinsVersion: "2.541.2",
			Token:          sentinelToken,
			SeedProfile:    SeedProfileSmoke,
		},
		StartedAt:     time.Now().UTC().Add(-2 * time.Second),
		FailedAt:      time.Now().UTC(),
		OriginalError: fmt.Errorf("assertion failed: saw %s", sentinelToken),
		Session:       sess,
		Recorder:      rec,
		FrameHistory: driver.FrameHistory{Entries: []driver.HistoryEntry{
			{At: time.Now().Add(-time.Millisecond), Kind: "keys"},
			{At: time.Now(), Kind: "frame", Text: "RECENT " + sentinelToken[:10] + "\x1b[31m" + sentinelToken[10:] + "\x1b[0m\x1b]52;c;clipboard-content\a"},
		}, DroppedFrames: 2},
		DoctorReport: &driver.DoctorReport{Checks: []driver.DoctorCheck{{OK: true, Description: "pane alive"}}},
	})
	if err != nil {
		t.Fatalf("CollectFailureBundle failed: %v", err)
	}

	// Verify expected artifacts exist.
	for _, rel := range []string{
		"manifest.json",
		"summary.md",
		"events.json",
		"screens/before.txt",
		"screens/failure.txt",
		"screens/failure.ansi",
		"screens/failure-cells.json",
		"screens/diff.txt",
		"logs/jenktui.log",
		"db/observations.json",
		"jenkins/state.json",
		"diagnostics/health.json",
	} {
		if _, err := os.Stat(filepath.Join(bundleDir, rel)); err != nil {
			t.Errorf("missing bundle artifact %s: %v", rel, err)
		}
	}

	history := readBundleFrameHistory(t, bundleDir)
	if len(history.Entries) != 2 || history.DroppedFrames != 2 || history.Entries[0].Kind != "keys" ||
		!history.Entries[0].At.Before(history.Entries[1].At) || history.Entries[1].Text != "RECENT [REDACTED]" {
		t.Fatalf("bad sanitized frame history: %+v", history)
	}

	// Verify excluded files NEVER appear inside failure-bundle/.
	for _, forbidden := range []string{"server.json", "runs.db", "logs/secret-extra.log"} {
		if _, err := os.Stat(filepath.Join(bundleDir, forbidden)); !os.IsNotExist(err) {
			t.Errorf("forbidden file %s exists in failure bundle", forbidden)
		}
	}

	// Walk EVERY file in bundleDir and assert the sentinel token never leaked.
	if err := filepath.WalkDir(bundleDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(data), sentinelToken) {
			t.Errorf("sentinel token leaked into %s", path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walking bundleDir: %v", err)
	}

	if manifest.LastPassingStep == nil || manifest.LastPassingStep.Name != "type" {
		t.Errorf("LastPassingStep=%+v, want type", manifest.LastPassingStep)
	}
	if manifest.FailedStep == nil || manifest.FailedStep.Name != "assert" {
		t.Errorf("FailedStep=%+v, want assert", manifest.FailedStep)
	}
}

func readBundleFrameHistory(t *testing.T, dir string) driver.FrameHistory {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, frameHistoryPath))
	if err != nil {
		t.Fatal(err)
	}
	var got driver.FrameHistory
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("invalid frame history JSON: %v", err)
	}
	return got
}

func TestBundleFrameHistoryRetainsWholeNewestEntriesWithinBudget(t *testing.T) {
	t.Parallel()
	now := time.Now()
	history := driver.FrameHistory{Entries: []driver.HistoryEntry{
		{At: now, Kind: "frame", Text: strings.Repeat("\x1b[31mred\n", 100)},
		{At: now.Add(time.Millisecond), Kind: "frame", Text: "new frame"},
		{At: now.Add(2 * time.Millisecond), Kind: "assert:failed"},
	}}
	limits := DefaultBundleSizeLimits()
	limits.MaxTotalBytes = 310
	w := bundleWriter{
		dir: t.TempDir(), limits: limits, totalBytes: 80,
		san: NewSanitizer(Sanitizer{Limits: limits}), manifest: &FailureBundleManifest{},
	}
	if err := w.writeFrameHistory(history); err != nil {
		t.Fatal(err)
	}
	got := readBundleFrameHistory(t, w.dir)
	if w.totalBytes > limits.MaxTotalBytes || len(w.manifest.Artifacts) != 1 || w.manifest.Artifacts[0].Truncated ||
		got.DroppedFrames != 1 || len(got.Entries) != 2 || got.Entries[0].Text != "new frame" || got.Entries[1].Kind != "assert:failed" {
		t.Fatalf("bad bounded history: %+v, artifacts=%+v total=%d", got, w.manifest.Artifacts, w.totalBytes)
	}
}

func TestCollectFailureBundleRetainsOriginalErrorOnCollectionFailure(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cfg := driver.Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	fake := newFakeDriverSession(cfg, "col-err-01")
	sess := &bundleTestSession{
		fakeDriverSession: fake,
		screenErr:         errors.New("tmux socket gone"),
		logErr:            errors.New("log unreadable"),
		jenkinsFn:         func(_ string) ([]byte, error) { return nil, errors.New("jenkins unreachable") },
	}

	origErr := errors.New("original assertion failure")
	bundleDir := filepath.Join(fake.EvidenceDir(), BundleDirName)
	manifest, err := CollectFailureBundle(context.Background(), BundleCollectRequest{
		BundleDir:     bundleDir,
		Scenario:      Scenario{ID: "col-err", Suite: "smoke", SeedProfile: SeedProfileSmoke},
		ScenarioRunID: "col-err-01",
		OriginalError: origErr,
		Session:       sess,
	})
	if err != nil {
		t.Fatalf("expected bundle written even when sub-collectors fail, got %v", err)
	}
	if !strings.Contains(manifest.OriginalError, "original assertion failure") {
		t.Fatalf("original error lost: %q", manifest.OriginalError)
	}
	if len(manifest.CollectionErrors) == 0 {
		t.Fatal("expected collection_errors recorded")
	}
}

func TestCollectFailureBundleSanitizesManifestAndSummary(t *testing.T) {
	t.Parallel()

	const sentinel = "MANIFEST_SENTINEL_9988776655"
	const fakeHome = "/home/real-dev-user-xyz"
	tmp := t.TempDir()
	cfg := driver.Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	fake := newFakeDriverSession(cfg, "col-san-01")
	sess := &bundleTestSession{
		fakeDriverSession: fake,
		screenErr:         fmt.Errorf("read %s/secret-screen failed: %s", fakeHome, sentinel),
	}

	rec := driver.NewMemoryRecorder(20)
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "step-ok-" + sentinel, Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAssert, Name: "step-fail-" + sentinel, Expected: "ok", Actual: "bad", Outcome: driver.OutcomeFailed, Error: "boom " + sentinel})

	bundleDir := filepath.Join(fake.EvidenceDir(), BundleDirName)
	manifest, err := CollectFailureBundle(context.Background(), BundleCollectRequest{
		BundleDir: bundleDir,
		Scenario: Scenario{
			ID:          "col-san",
			Suite:       "smoke",
			Description: "desc with " + sentinel + " at " + fakeHome,
			SeedProfile: SeedProfileSmoke,
		},
		ScenarioRunID: "col-san-01",
		RealHome:      fakeHome,
		Env: EnvInfo{
			ContainerName: "ctr-" + sentinel,
			Token:         sentinel,
			SeedProfile:   SeedProfileSmoke,
			StartupFacts: StartupFacts{
				StartupMode:    "cold-seeded",
				FallbackReason: "docker: " + sentinel + "\nat " + fakeHome + " https://user:pw-in-url@registry.test/v2",
			},
		},
		EnvImage:      "img-" + sentinel,
		OriginalError: errors.New("unknown failure"),
		Session:       sess,
		Recorder:      rec,
		DoctorReport: &driver.DoctorReport{
			Checks: []driver.DoctorCheck{{OK: false, Description: "check failed: " + sentinel}},
		},
		DoctorErr: errors.New("doctor boom: " + sentinel),
	})
	if err != nil {
		t.Fatalf("CollectFailureBundle failed: %v", err)
	}

	for _, rel := range []string{bundleManifestFile, bundleSummaryFile} {
		data, readErr := os.ReadFile(filepath.Join(bundleDir, rel))
		if readErr != nil {
			t.Fatalf("read %s: %v", rel, readErr)
		}
		if strings.Contains(string(data), sentinel) {
			t.Errorf("sentinel leaked into %s:\n%s", rel, string(data))
		}
		if strings.Contains(string(data), fakeHome) {
			t.Errorf("raw real home path leaked into %s:\n%s", rel, string(data))
		}
	}
	reason := manifest.Environment.FallbackReason
	if strings.Contains(reason, "\n") || strings.Contains(reason, "pw-in-url") || !strings.HasPrefix(reason, "docker: ") {
		t.Errorf("fallback reason not sanitized to one line: %q", reason)
	}
	if strings.Contains(manifest.Scenario.Description, sentinel) {
		t.Errorf("returned manifest.Scenario.Description contains sentinel: %q", manifest.Scenario.Description)
	}
	if strings.Contains(strings.Join(manifest.Classification.Signals, " "), sentinel) {
		t.Errorf("classification signals contain sentinel: %v", manifest.Classification.Signals)
	}
	if strings.Contains(strings.Join(manifest.CollectionErrors, " "), sentinel) {
		t.Errorf("collection_errors contain sentinel: %v", manifest.CollectionErrors)
	}
	if !strings.Contains(strings.Join(manifest.CollectionErrors, " "), "<USER_HOME>") {
		t.Errorf("expected <USER_HOME> placeholder in collection_errors, got %v", manifest.CollectionErrors)
	}
}

func TestCollectFailureBundleRedactsTypedAndJoinedKeyInputs(t *testing.T) {
	t.Parallel()

	const extraSecret = "XYZ99"
	tmp := t.TempDir()
	cfg := driver.Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	fake := newFakeDriverSession(cfg, "col-key-01")

	rec := driver.NewMemoryRecorder(20)
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "type", Input: "arbitrary-private-text", Sensitive: true, Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "keys", Input: "X Y Z 9 9 Enter", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "keys", Input: "j k Enter", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAssert, Name: "assert", Outcome: driver.OutcomeFailed, Error: "assertion failed"})

	bundleDir := filepath.Join(fake.EvidenceDir(), BundleDirName)
	if _, err := CollectFailureBundle(context.Background(), BundleCollectRequest{
		BundleDir:     bundleDir,
		Scenario:      Scenario{ID: "col-key", Suite: "smoke", SeedProfile: SeedProfileSmoke},
		ScenarioRunID: "col-key-01",
		OriginalError: errors.New("assertion failed"),
		Recorder:      rec,
		ExtraSecrets:  []string{extraSecret},
	}); err != nil {
		t.Fatalf("CollectFailureBundle failed: %v", err)
	}

	evData, err := os.ReadFile(filepath.Join(bundleDir, bundleEventsFile))
	if err != nil {
		t.Fatalf("read events.json: %v", err)
	}
	evStr := string(evData)
	if strings.Contains(evStr, "arbitrary-private-text") {
		t.Errorf("sensitive type input leaked into events.json:\n%s", evStr)
	}
	if !strings.Contains(evStr, "[REDACTED_INPUT]") {
		t.Errorf("expected [REDACTED_INPUT] in events.json:\n%s", evStr)
	}
	if strings.Contains(evStr, "X Y Z 9 9") {
		t.Errorf("joined SendKeys secret leaked into events.json:\n%s", evStr)
	}
	if !strings.Contains(evStr, "j k Enter") {
		t.Errorf("expected non-secret keys preserved in events.json:\n%s", evStr)
	}
}

func TestCollectFailureBundleStepSelectionIgnoresPostFailureAndRecoveredFailures(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cfg := driver.Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	fake := newFakeDriverSession(cfg, "col-step-01")

	rec := driver.NewMemoryRecorder(20)
	rec.Record(driver.RecordedEvent{Kind: driver.EventPrecondition, Name: "verify_baseline", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventWait, Name: "wait_absent", Expected: "absent /spinner/", Actual: "pattern still visible", Outcome: driver.OutcomeTimeout, Error: "timed out"})
	rec.Record(driver.RecordedEvent{Kind: driver.EventJenkins, Name: "jenkins", Target: "/job/optional", Outcome: driver.OutcomeFailed, Error: "HTTP 404"})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAction, Name: "keys", Input: "Enter", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventAssert, Name: "assert", Expected: "Build #99 SUCCESS", Actual: "FAILURE", Outcome: driver.OutcomeFailed, Error: "assertion failed"})
	// A deferred best-effort probe can record a later error before Run returns.
	rec.Record(driver.RecordedEvent{Kind: driver.EventJenkins, Name: "jenkins", Target: "/job/cleanup", Outcome: driver.OutcomeFailed, Error: "cleanup probe: HTTP 404"})
	cutoff := rec.LastSeq()
	// Post-failure teardown diagnostics must be excluded from last_passing_step.
	rec.Record(driver.RecordedEvent{Kind: driver.EventSnap, Name: "snap", Target: "after", Outcome: driver.OutcomeOK})
	rec.Record(driver.RecordedEvent{Kind: driver.EventPrecondition, Name: "doctor", Target: "after", Outcome: driver.OutcomeOK})

	bundleDir := filepath.Join(fake.EvidenceDir(), BundleDirName)
	manifest, err := CollectFailureBundle(context.Background(), BundleCollectRequest{
		BundleDir:        bundleDir,
		Scenario:         Scenario{ID: "col-step", Suite: "smoke", SeedProfile: SeedProfileSmoke},
		ScenarioRunID:    "col-step-01",
		OriginalError:    fmt.Errorf("verifying build: %w", errors.New("assertion failed")),
		Recorder:         rec,
		FailureCutoffSeq: cutoff,
	})
	if err != nil {
		t.Fatalf("CollectFailureBundle failed: %v", err)
	}

	if manifest.LastPassingStep == nil || manifest.LastPassingStep.Name != "keys" {
		t.Fatalf("LastPassingStep=%+v, want keys (ignoring post-failure snap/doctor)", manifest.LastPassingStep)
	}
	if manifest.FailedStep == nil || manifest.FailedStep.Name != "assert" {
		t.Fatalf("FailedStep=%+v, want assert (ignoring earlier tolerated timeout/404)", manifest.FailedStep)
	}
	if manifest.Expected != "Build #99 SUCCESS" || manifest.Actual != "FAILURE" {
		t.Fatalf("expected/actual = %q / %q, want %q / %q", manifest.Expected, manifest.Actual, "Build #99 SUCCESS", "FAILURE")
	}
}

func TestRunCLIFailureBundlePreservesInvocationAndEnvironment(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	evidenceRoot := filepath.Join(tmp, "evid")
	args := []string{"-suite", "smoke", "-fail-fast", "-state-root", filepath.Join(tmp, "state"), "-evidence-root", evidenceRoot}
	reg := testRegistry(t,
		Scenario{
			ID: "fail", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(context.Context, *ScenarioContext) error { return errors.New("intentional failure") },
		},
		Scenario{
			ID: "not-run", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(context.Context, *ScenarioContext) error {
				t.Error("fail-fast should skip the second scenario")
				return nil
			},
		},
	)
	var out, stderr bytes.Buffer
	code := runCLIWithDeps(context.Background(), args, reg, cliDeps{
		repoRoot: filepath.Join(tmp, "repo"),
		builder:  func(_ context.Context, _, outPath string) (string, error) { return outPath, nil },
		env: &fakeEnvBackend{startFn: func(_ context.Context, opts EnvStartOptions) (EnvInfo, error) {
			return EnvInfo{
				InstanceID:     opts.InstanceID,
				JenkinsVersion: "2.541.2",
				Image:          formatProvenanceImage("docker-jenkins-lts:latest", "sha256:abc123"),
				FixtureVersion: formatFixtureVersion("sha256:deadbeef", "1702ab4", true),
				SeedProfile:    opts.SeedProfile,
			}, nil
		}},
	}, &out, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "intentional failure") {
		t.Fatalf("expected the deliberate scenario failure, exit=%d, stderr=%s", code, &stderr)
	}
	paths, err := filepath.Glob(filepath.Join(evidenceRoot, "*", "scenarios", "*", BundleDirName, bundleManifestFile))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one failure manifest, got %v (err=%v)", paths, err)
	}
	manifest, err := ReadFailureManifest(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := filepath.Dir(paths[0])
	if !manifest.Invocation.FailFast {
		t.Error("expected Invocation.FailFast=true")
	}
	if strings.Join(manifest.Invocation.CommandArgs, " ") != strings.Join(args, " ") {
		t.Errorf("Invocation.CommandArgs=%q, want %q", manifest.Invocation.CommandArgs, args)
	}
	if manifest.Environment.Image != "docker-jenkins-lts:latest (sha256:abc123)" {
		t.Errorf("Environment.Image=%q", manifest.Environment.Image)
	}
	if manifest.Environment.FixtureVersion != "1702ab4-dirty sha256:deadbeef" {
		t.Errorf("Environment.FixtureVersion=%q", manifest.Environment.FixtureVersion)
	}
	summaryBytes, err := os.ReadFile(filepath.Join(bundleDir, bundleSummaryFile))
	if err != nil {
		t.Fatalf("read summary.md: %v", err)
	}
	summary := string(summaryBytes)
	for _, want := range []string{"-suite smoke -fail-fast", "docker-jenkins-lts:latest (sha256:abc123)", "1702ab4-dirty sha256:deadbeef"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary.md missing %q:\n%s", want, summary)
		}
	}
}

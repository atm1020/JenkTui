package main

import (
	"context"
	"database/sql"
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
	rec.Record(driver.RecordedEvent{Kind: driver.EventAssert, Name: "assert", Expected: "Build #42 SUCCESS", Actual: "FAILURE", Outcome: driver.OutcomeFailed, Error: "assertion failed"})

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
		DoctorReport:  &driver.DoctorReport{Checks: []driver.DoctorCheck{{OK: true, Description: "pane alive"}}},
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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestReplayCLIUsesFreshFixtureAndStopsAtRecordedFailure(t *testing.T) {
	const failedStep = "fixture-build-selected"
	for _, tc := range []struct {
		name, verdict, step, failRegion, signal string
		badFixture, badCleanup, badInput        bool
		wantCode                                int
	}{
		{name: "corrected", verdict: replayPassed, step: failedStep},
		{name: "same failure", verdict: replayReproduced, step: failedStep, failRegion: driver.PaneRegionRegex(navBuildsRe).String(), signal: "mismatch"},
		{name: "different failure at same step", verdict: replayDiverged, step: failedStep, failRegion: driver.PaneRegionRegex(navBuildsRe).String(), signal: "region", wantCode: 1},
		{name: "earlier failure", verdict: replayDiverged, step: "search-ready", failRegion: driver.DialogRegion(navSearchTitle).String(), signal: "region", wantCode: 1},
		{name: "missing fixture", verdict: replayUnmet, step: "baseline", badFixture: true, wantCode: 2},
		{name: "cleanup error", verdict: replayDiverged, step: "cleanup", badCleanup: true, wantCode: 1},
		{name: "unsafe refuses before execution", verdict: replayUnmet, step: "open-search", badInput: true, wantCode: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, input := t.TempDir(), t.TempDir()
			writeOriginalReplayTrace(t, input, failedStep, tc.badInput)
			before, err := os.ReadFile(filepath.Join(input, bundleEventsFile))
			if err != nil {
				t.Fatal(err)
			}
			var session *replayFakeSession
			backend := &fakeEnvBackend{
				startFn: func(_ context.Context, opts EnvStartOptions) (EnvInfo, error) {
					digest := strings.Repeat("a", 64)
					if tc.badFixture {
						digest = strings.Repeat("b", 64)
					}
					return EnvInfo{JenkinsURL: fmt.Sprintf("http://127.0.0.1:%d", opts.Port), JenkinsVersion: "test", SeedProfile: opts.SeedProfile, FixtureVersion: "fresh sha256:" + digest}, nil
				},
				downFn: func(context.Context, string, string, io.Writer, io.Writer) error {
					if tc.badCleanup {
						return errors.New("cleanup test failure")
					}
					return nil
				},
			}
			builds := 0
			deps := cliDeps{
				repoRoot: repo, env: backend,
				builder: func(_ context.Context, _, out string) (string, error) { builds++; return out, nil },
				sessionFactory: func(cfg driver.Config, id string) (DriverSession, error) {
					session = &replayFakeSession{fakeDriverSession: newFakeDriverSession(cfg, id), failRegion: tc.failRegion, signal: tc.signal}
					return session, nil
				},
			}
			var stdout, stderr bytes.Buffer
			if code := runCLIWithDeps(context.Background(), []string{"-replay", input}, defaultRegistry(), deps, &stdout, &stderr); code != tc.wantCode {
				t.Fatalf("exit %d, want %d; stdout=%s stderr=%s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			if tc.badInput {
				if builds != 0 || backend.startCalls != 0 || session != nil || !strings.Contains(stderr.String(), tc.verdict+" at "+tc.step) {
					t.Fatalf("unsafe trace started runner or produced wrong diagnostic: %s", stderr.String())
				}
				return
			}
			if builds != 1 || backend.startCalls != 1 || backend.downCalls != 1 || !backend.lastStartOpts.Fresh {
				t.Fatalf("replay did not use a single fresh owned environment")
			}
			if tc.badFixture && session != nil {
				t.Fatal("terminal launched before validating fixture provenance")
			}
			if tc.step == failedStep {
				if session.cfg.Cols != 140 || session.cfg.Rows != 40 || session.downCalls != 1 || session.typed != navJobName ||
					!slices.Equal(session.keys, []string{"C-p", "Enter", "Enter"}) ||
					!strings.Contains(session.checked, "#42(?:") || strings.Contains(session.checked, "#1(?:") {
					t.Fatalf("wrong fixture binding or executed past failure: %+v", session)
				}
			}
			matches, err := filepath.Glob(filepath.Join(repo, "dist", "e2e-replay", "*", "replay.json"))
			if err != nil || len(matches) != 1 {
				t.Fatalf("missing replay report: %v %v", matches, err)
			}
			data, err := os.ReadFile(matches[0])
			var report replayReport
			if err != nil || json.Unmarshal(data, &report) != nil || report.Verdict != tc.verdict || report.Step != tc.step || report.Original.Step != failedStep {
				t.Fatalf("unexpected replay report %s: %v", data, err)
			}
			entries, err := os.ReadDir(filepath.Dir(matches[0]))
			if err != nil || len(entries) != 1 && len(entries) != 2 {
				t.Fatalf("unexpected private scratch or raw evidence: %v %v", entries, err)
			}
			for _, entry := range entries {
				if entry.Name() != "replay.json" && entry.Name() != report.Evidence {
					t.Fatalf("unexpected evidence: %s", entry.Name())
				}
			}
			after, err := os.ReadFile(filepath.Join(input, bundleEventsFile))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("original bundle was modified")
			}
		})
	}
}

func writeOriginalReplayTrace(t *testing.T, dir, failedStep string, badInput bool) {
	t.Helper()
	var events []driver.RecordedEvent
	for _, step := range replayBuildSpecs() {
		for _, child := range step.trace {
			e := driver.RecordedEvent{Kind: child.kind, Name: child.name, Target: child.target, Input: child.input, Sensitive: child.sensitive, Outcome: driver.OutcomeOK}
			if badInput && step.id == "open-search" {
				e.Input = "; run-shell fabricated-command"
			}
			events = append(events, e)
		}
		marker := driver.RecordedEvent{Kind: driver.EventAssert, Name: replayMarker + step.id, Outcome: driver.OutcomeOK}
		if step.id == failedStep {
			events[len(events)-1].Outcome = driver.OutcomeTimeout
			marker.Outcome, marker.Actual, marker.Error = driver.OutcomeTimeout, "mismatch", "selection did not match #1"
			events = append(events, marker)
			break
		}
		events = append(events, marker)
	}
	for i := range events {
		events[i].Seq = i + 1
	}
	last := events[len(events)-1]
	m := FailureBundleManifest{
		SchemaVersion: BundleSchemaVersion, BundleID: "recorded", Status: "failed",
		Classification: FailureClassification{Category: FailureCategoryAssertion},
		Scenario:       BundleScenarioInfo{ID: replayBuildID, Suite: replaySuite, SeedProfile: SeedProfileSmoke},
		Environment:    BundleEnvironmentInfo{JenkinsURL: "http://127.0.0.1:18080", SeedProfile: SeedProfileSmoke, FixtureVersion: "sha256:" + strings.Repeat("a", 64)},
		Terminal:       BundleTerminalInfo{Cols: 140, Rows: 40, Term: "xterm-256color", ColorTerm: "truecolor"},
		FailedStep:     &BundleStepRef{Seq: last.Seq, Kind: string(last.Kind), Name: last.Name},
	}
	writeReplayTestBundle(t, dir, m, replayTestJSON(t, events), "")
}

type replayFakeSession struct {
	*fakeDriverSession
	keys                       []string
	typed, checked, failRegion string
	signal                     string
}

func (s *replayFakeSession) Jenkins(_ context.Context, path string) ([]byte, error) {
	if path != replayBuildAPI {
		return nil, fmt.Errorf("unexpected fixture path: %s", path)
	}
	return []byte(`{"lastCompletedBuild":{"number":42,"result":"SUCCESS"}}`), nil
}

func (s *replayFakeSession) WaitCrumb(context.Context, *regexp.Regexp, time.Duration) (string, error) {
	return "job ready", nil
}

func (s *replayFakeSession) WaitAssert(_ context.Context, spec driver.CheckSpec, _ time.Duration) (driver.CheckResult, error) {
	s.checked = spec.Summary()
	if spec.Region.String() == s.failRegion {
		err := &driver.AssertError{Err: driver.ErrTimeout, Spec: spec}
		if s.signal == "mismatch" {
			err.ResolvedRect = &driver.Rect{}
			err.Failures = []driver.ClauseFailure{{Clause: spec.Summary(), Reason: "not selected"}}
		}
		return driver.CheckResult{}, err
	}
	return driver.CheckResult{OK: true}, nil
}

func (s *replayFakeSession) SendKeys(_ context.Context, keys ...string) error {
	s.keys = append(s.keys, keys...)
	return nil
}

func (s *replayFakeSession) Type(_ context.Context, txt string) error { s.typed = txt; return nil }

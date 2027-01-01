package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestReplayBundleValidation(t *testing.T) {
	scenario := Scenario{ID: "test-replay", Suite: "test", SeedProfile: SeedProfileSmoke}
	steps := []replayStepSpec{
		{id: "open", trace: []replayTrace{{kind: driver.EventAction, name: "keys", input: "C-p"}}},
		{id: "selection", trace: []replayTrace{{kind: driver.EventAssert, name: "assert", target: "screen"}}},
	}
	for _, tc := range []struct {
		name, want string
		alter      func(*FailureBundleManifest, *[]driver.RecordedEvent)
		file       string
	}{
		{name: "array"},
		{name: "v1 string", file: "wrap"},
		{name: "pre-seeded", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Environment.StartupFacts = StartupFacts{StartupMode: "pre-seeded", FixtureImageHash: "cca2cac5e9bff739"}
		}},
		{name: "cold fallback", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Environment.StartupFacts = StartupFacts{StartupMode: "cold-seeded", FallbackReason: "image missing"}
		}},
		{name: "schema", want: "manifest", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.SchemaVersion = "999" }},
		{name: "scenario", want: "scenario", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.Scenario.ID = "unknown" }},
		{name: "seed", want: "scenario", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.Environment.SeedProfile = "other" }},
		{name: "fixture", want: "fixture", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.Environment.FixtureVersion = "" }},
		{name: "editor", want: "terminal", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.Terminal.HasEditor = true }},
		{name: "remote", want: "environment", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Environment.JenkinsURL = "http://remote.test:18080"
		}},
		{name: "protected port", want: "environment", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Environment.JenkinsURL = "http://127.0.0.1:8080"
		}},
		{name: "traversal", want: "manifest", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Artifacts = []BundleArtifact{{Path: "a/../events.json"}}
		}},
		{name: "duplicate index", want: "manifest", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) {
			m.Artifacts = []BundleArtifact{{Path: bundleEventsFile}}
		}},
		{name: "shell", want: "open", alter: func(_ *FailureBundleManifest, e *[]driver.RecordedEvent) { (*e)[0].Input = "run-shell echo forbidden" }},
		{name: "unknown step", want: "selection", alter: func(_ *FailureBundleManifest, e *[]driver.RecordedEvent) { (*e)[3].Name = replayMarker + "other" }},
		{name: "missing required action", want: "open", alter: func(_ *FailureBundleManifest, e *[]driver.RecordedEvent) { *e = (*e)[1:] }},
		{name: "missing failed step", want: "events", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.FailedStep = nil }},
		{name: "wrong failure seq", want: "selection", alter: func(m *FailureBundleManifest, _ *[]driver.RecordedEvent) { m.FailedStep.Seq = 69 }},
		{name: "action after failure", want: "selection", alter: func(_ *FailureBundleManifest, e *[]driver.RecordedEvent) { *e = append(*e, (*e)[0]) }},
		{name: "missing events", want: "events", file: "missing"},
		{name: "symlink", want: "events", file: "link"},
		{name: "tampering", want: "events", file: "tamper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := []driver.RecordedEvent{
				{Kind: driver.EventAction, Name: "keys", Input: "C-p", Outcome: driver.OutcomeOK},
				{Kind: driver.EventAssert, Name: replayMarker + "open", Outcome: driver.OutcomeOK},
				{Kind: driver.EventAssert, Name: "assert", Target: "screen", Outcome: driver.OutcomeTimeout, Error: "timeout"},
				{Kind: driver.EventAssert, Name: replayMarker + "selection", Outcome: driver.OutcomeTimeout, Actual: "mismatch", Error: "timeout"},
				{Kind: driver.EventSnap, Name: "snap", Target: "after", Outcome: driver.OutcomeOK},
			}
			m := FailureBundleManifest{
				SchemaVersion: BundleSchemaVersion, BundleID: "original", Status: "failed",
				Classification: FailureClassification{Category: FailureCategoryAssertion},
				Scenario:       BundleScenarioInfo{ID: scenario.ID, Suite: scenario.Suite, SeedProfile: scenario.SeedProfile},
				Environment:    BundleEnvironmentInfo{JenkinsURL: "http://127.0.0.1:18080", SeedProfile: SeedProfileSmoke, FixtureVersion: "revision sha256:" + strings.Repeat("a", 64)},
				Terminal:       BundleTerminalInfo{Cols: 140, Rows: 40, Term: "xterm-256color", ColorTerm: "truecolor"},
				FailedStep:     &BundleStepRef{Seq: 4, Kind: string(driver.EventAssert), Name: replayMarker + "selection"},
			}
			if tc.alter != nil {
				tc.alter(&m, &events)
			}
			for i := range events {
				events[i].Seq = i + 1
			}
			data := replayTestJSON(t, events)
			if tc.file == "wrap" {
				data = replayTestJSON(t, string(data))
			}
			dir := t.TempDir()
			writeReplayTestBundle(t, dir, m, data, tc.file)
			plan, err := loadReplayPlan(dir, scenario, steps)
			if tc.want != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.want+":") {
					t.Fatalf("expected refusal at %s, got %v", tc.want, err)
				}
				return
			}
			if err != nil || plan.failure != (replayFailure{step: "selection", seq: 4, outcome: driver.OutcomeTimeout, signal: "mismatch"}) || plan.terminal.Cols != 140 {
				t.Fatalf("plan=%+v err=%v", plan, err)
			}
		})
	}
}

func replayTestJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeReplayTestBundle(t *testing.T, dir string, m FailureBundleManifest, data []byte, mode string) {
	t.Helper()
	sha := sha256.Sum256(data)
	m.Artifacts = append(m.Artifacts, BundleArtifact{Path: bundleEventsFile, Category: "replay", SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sha[:8])})
	if err := os.WriteFile(filepath.Join(dir, bundleManifestFile), replayTestJSON(t, m), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, bundleEventsFile)
	switch mode {
	case "missing":
		return
	case "link":
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.WriteFile(outside, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, file); err != nil {
			t.Fatal(err)
		}
		return
	case "tamper":
		data[0] = ' '
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

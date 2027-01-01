package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAndReadFailureBundleManifestAndSummary(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), BundleDirName)
	in := FailureBundleManifest{
		SchemaVersion: BundleSchemaVersion,
		BundleID:      "e2e-test-01-home-auth",
		CreatedAt:     "2026-12-26T20:45:00Z",
		Status:        "failed",
		Classification: FailureClassification{
			Category:   FailureCategoryAssertion,
			Confidence: "high",
			Summary:    "expected home breadcrumb did not match",
			Signals:    []string{"ErrAssertionFailed", "expected != actual"},
		},
		Scenario: BundleScenarioInfo{
			ID:          "home-authenticated",
			RecipeID:    "recipe-home-01",
			Suite:       "smoke",
			Description: "Authenticated user reaches home screen",
			SeedProfile: SeedProfileSmoke,
		},
		Revision: BundleRevisionInfo{
			GitCommit:   "72dd5a9",
			GitDescribe: "v1.0.0-10-g72dd5a9",
			GoVersion:   "go1.26.0",
			BinaryName:  "jenktui",
			BinarySHA:   "deadbeef",
		},
		Invocation: BundleInvocationInfo{
			SuiteRunID:     "e2e-12262045-abcd1234",
			ScenarioRunID:  "abcd1234-01-home-auth",
			Index:          1,
			CommandArgs:    []string{"-scenario", "home-authenticated"},
			FailFast:       true,
			TimeoutMS:      30000,
			PollIntervalMS: 250,
		},
		Environment: BundleEnvironmentInfo{
			JenkinsURL:     "http://127.0.0.1:18080",
			JenkinsVersion: "2.541.2",
			SeedProfile:    SeedProfileSmoke,
			ContainerName:  "jenktui-smoke-1",
			VolumeName:     "jenktui-smoke-vol-1",
			Image:          "jenkins/jenkins:lts",
			OS:             "linux",
			Arch:           "amd64",
			StartupFacts:   StartupFacts{StartupMode: "cold-seeded", FixtureImageHash: "cca2cac5e9bff739", FallbackReason: "image missing"},
		},
		Terminal: BundleTerminalInfo{
			Cols:         160,
			Rows:         45,
			Term:         "xterm-256color",
			ColorTerm:    "truecolor",
			SecondServer: false,
			HasEditor:    true,
		},
		Timing: BundleTimingInfo{
			StartedAt:        "2026-12-26T20:44:50Z",
			FailedAt:         "2026-12-26T20:44:59Z",
			BundleStartedAt:  "2026-12-26T20:44:59Z",
			BundleFinishedAt: "2026-12-26T20:45:00Z",
			DurationMS:       9000,
			CollectionMS:     120,
		},
		LastPassingStep: &BundleStepRef{
			Seq:    3,
			Kind:   "wait",
			Name:   "wait",
			At:     "2026-12-26T20:44:55Z",
			Detail: "Jenkins 2.541.2",
		},
		FailedStep: &BundleStepRef{
			Seq:      4,
			Kind:     "assert",
			Name:     "crumb",
			At:       "2026-12-26T20:44:59Z",
			Detail:   "footer breadcrumb mismatch",
			Expected: "admin.*Local.*home",
			Actual:   "login screen",
		},
		Expected:         "admin.*Local.*home",
		Actual:           "login screen",
		OriginalError:    "assertion failed: wrong breadcrumb",
		CollectionErrors: []string{"jenkins queue unavailable"},
		Omissions: []BundleOmission{
			{Item: "logs/debug.log", Reason: "not in allowlist"},
		},
		Artifacts: []BundleArtifact{
			{
				Path:        "screens/failure.txt",
				Category:    "screen",
				SizeBytes:   512,
				Truncated:   false,
				Redacted:    true,
				SHA256:      "abc123",
				Description: "Failure screen (plain text)",
			},
		},
	}

	if err := WriteFailureBundle(dir, in); err != nil {
		t.Fatalf("WriteFailureBundle failed: %v", err)
	}

	got, err := ReadFailureManifest(filepath.Join(dir, bundleManifestFile))
	if err != nil {
		t.Fatalf("ReadFailureManifest failed: %v", err)
	}
	if got.SchemaVersion != BundleSchemaVersion {
		t.Fatalf("schema_version=%q, want %q", got.SchemaVersion, BundleSchemaVersion)
	}
	if got.Scenario.ID != in.Scenario.ID || got.Scenario.RecipeID != in.Scenario.RecipeID {
		t.Fatalf("scenario mismatch: got %+v", got.Scenario)
	}
	if got.LastPassingStep == nil || got.LastPassingStep.Seq != 3 {
		t.Fatalf("last_passing_step mismatch: %+v", got.LastPassingStep)
	}
	if got.Expected != in.Expected || got.Actual != in.Actual {
		t.Fatalf("expected/actual mismatch: %q vs %q", got.Expected, got.Actual)
	}

	summaryBytes, err := os.ReadFile(filepath.Join(dir, bundleSummaryFile))
	if err != nil {
		t.Fatalf("reading summary.md: %v", err)
	}
	summary := string(summaryBytes)
	for _, want := range []string{
		"home-authenticated",
		"recipe-home-01",
		"assertion_failure",
		"72dd5a9",
		"e2e-12262045-abcd1234",
		"2.541.2",
		"160x45",
		"9000ms",
		"#3 `wait:wait`",
		"#4 `assert:crumb`",
		"admin.*Local.*home",
		"login screen",
		"screens/failure.txt",
		"logs/debug.log",
		"jenkins queue unavailable",
		"- **Jenkins startup:** `mode=cold-seeded, fixture image hash=cca2cac5e9bff739, fallback reason: image missing`\n",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary.md missing %q", want)
		}
	}
	if got.Environment.StartupFacts != in.Environment.StartupFacts {
		t.Errorf("startup facts=%+v", got.Environment.StartupFacts)
	}

	// A bundle written before the startup facts existed shows nothing about them.
	got.Environment.StartupFacts = StartupFacts{}
	if old := RenderFailureSummary(got); strings.Contains(old, "Jenkins startup") || strings.Contains(old, "cold-seeded") {
		t.Errorf("old bundle claims a startup mode:\n%s", old)
	}
}

func TestFailureBundleValidationRejectsBadVersionAndTraversal(t *testing.T) {
	t.Parallel()

	base := FailureBundleManifest{
		SchemaVersion:  BundleSchemaVersion,
		BundleID:       "b1",
		Status:         "failed",
		Scenario:       BundleScenarioInfo{ID: "sc1"},
		Classification: FailureClassification{Category: FailureCategoryUnknown},
	}

	cases := []struct {
		name   string
		mutate func(m *FailureBundleManifest)
	}{
		{name: "wrong schema version", mutate: func(m *FailureBundleManifest) { m.SchemaVersion = "9.9.9" }},
		{name: "empty bundle id", mutate: func(m *FailureBundleManifest) { m.BundleID = "" }},
		{name: "empty scenario id", mutate: func(m *FailureBundleManifest) { m.Scenario.ID = "" }},
		{name: "missing category", mutate: func(m *FailureBundleManifest) { m.Classification.Category = "" }},
		{name: "path traversal", mutate: func(m *FailureBundleManifest) { m.Artifacts = []BundleArtifact{{Path: "../secret"}} }},
		{name: "absolute path", mutate: func(m *FailureBundleManifest) { m.Artifacts = []BundleArtifact{{Path: "/etc/passwd"}} }},
		{name: "backslash path", mutate: func(m *FailureBundleManifest) { m.Artifacts = []BundleArtifact{{Path: `a\b`}} }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := base
			tc.mutate(&m)
			err := m.Validate()
			if !errors.Is(err, ErrInvalidBundleManifest) {
				t.Fatalf("Validate()=%v, want ErrInvalidBundleManifest", err)
			}
		})
	}
}

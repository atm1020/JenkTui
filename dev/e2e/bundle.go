package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	// BundleSchemaVersion identifies the versioned failure bundle manifest schema.
	BundleSchemaVersion = "1.0.0"

	// BundleDirName is the subdirectory inside a scenario evidence directory
	// that holds the sanitized, agent-ready failure bundle.
	BundleDirName = "failure-bundle"

	bundleManifestFile = "manifest.json"
	bundleSummaryFile  = "summary.md"
	bundleEventsFile   = "events.json"

	bundleDirMode  = 0o700
	bundleFileMode = 0o600
)

// ErrInvalidBundleManifest reports a manifest that fails schema validation.
var ErrInvalidBundleManifest = errors.New("invalid failure bundle manifest")

// FailureCategory classifies an observable E2E failure.
type FailureCategory string

const (
	FailureCategoryAssertion      FailureCategory = "assertion_failure"
	FailureCategoryDeadApp        FailureCategory = "dead_app"
	FailureCategoryTimeout        FailureCategory = "timeout"
	FailureCategoryMissingFixture FailureCategory = "missing_fixture"
	FailureCategoryEnvironment    FailureCategory = "environment_error"
	FailureCategoryPanic          FailureCategory = "panic"
	FailureCategoryRouterBug      FailureCategory = "router_bug"
	FailureCategoryHealthCheck    FailureCategory = "health_check_failure"
	FailureCategoryUnknown        FailureCategory = "unknown"
)

// FailureClassification captures the deterministic diagnosis inferred from
// observable failure signals.
type FailureClassification struct {
	Category   FailureCategory `json:"category"`
	Confidence string          `json:"confidence"`
	Summary    string          `json:"summary"`
	Signals    []string        `json:"signals,omitempty"`
}

// BundleScenarioInfo identifies the failing scenario and recipe.
type BundleScenarioInfo struct {
	ID          string      `json:"id"`
	RecipeID    string      `json:"recipe_id,omitempty"`
	Suite       string      `json:"suite"`
	Description string      `json:"description,omitempty"`
	SeedProfile SeedProfile `json:"seed_profile"`
}

// BundleRevisionInfo captures source/binary revision metadata without exposing
// raw user homes or credentials.
type BundleRevisionInfo struct {
	GitCommit   string `json:"git_commit,omitempty"`
	GitDescribe string `json:"git_describe,omitempty"`
	GoVersion   string `json:"go_version,omitempty"`
	BinaryName  string `json:"binary_name,omitempty"`
	BinarySHA   string `json:"binary_sha256,omitempty"`
}

// BundleInvocationInfo captures how the failing suite/scenario was invoked.
type BundleInvocationInfo struct {
	SuiteRunID     string   `json:"suite_run_id"`
	ScenarioRunID  string   `json:"scenario_run_id"`
	Index          int      `json:"index"`
	CommandArgs    []string `json:"command_args,omitempty"`
	FailFast       bool     `json:"fail_fast,omitempty"`
	TimeoutMS      int64    `json:"timeout_ms,omitempty"`
	PollIntervalMS int64    `json:"poll_interval_ms,omitempty"`
}

// BundleEnvironmentInfo captures fixture and runtime environment metadata.
// Credentials, tokens, and full environment dumps are intentionally excluded.
type BundleEnvironmentInfo struct {
	JenkinsURL     string      `json:"jenkins_url,omitempty"`
	JenkinsVersion string      `json:"jenkins_version,omitempty"`
	SeedProfile    SeedProfile `json:"seed_profile,omitempty"`
	FixtureVersion string      `json:"fixture_version,omitempty"`
	InstanceID     string      `json:"instance_id,omitempty"`
	ContainerName  string      `json:"container_name,omitempty"`
	VolumeName     string      `json:"volume_name,omitempty"`
	Image          string      `json:"image,omitempty"`
	OS             string      `json:"os,omitempty"`
	Arch           string      `json:"arch,omitempty"`
	StartupFacts
}

// BundleTerminalInfo captures terminal geometry and settings used for the run.
type BundleTerminalInfo struct {
	Cols         int    `json:"cols"`
	Rows         int    `json:"rows"`
	Term         string `json:"term,omitempty"`
	ColorTerm    string `json:"colorterm,omitempty"`
	SecondServer bool   `json:"second_server,omitempty"`
	HasEditor    bool   `json:"has_editor,omitempty"`
}

// BundleTimingInfo records scenario and bundle-collection timing in UTC.
type BundleTimingInfo struct {
	StartedAt        string `json:"started_at"`
	FailedAt         string `json:"failed_at"`
	BundleStartedAt  string `json:"bundle_started_at"`
	BundleFinishedAt string `json:"bundle_finished_at"`
	DurationMS       int64  `json:"duration_ms"`
	CollectionMS     int64  `json:"collection_ms"`
}

// BundleStepRef summarizes the last passing step or the first failed step.
type BundleStepRef struct {
	Seq      int    `json:"seq"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	At       string `json:"at,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

// BundleArtifact describes one sanitized file exported inside the bundle.
type BundleArtifact struct {
	Path        string `json:"path"`
	Category    string `json:"category"`
	SizeBytes   int64  `json:"size_bytes"`
	Truncated   bool   `json:"truncated,omitempty"`
	Redacted    bool   `json:"redacted,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Description string `json:"description,omitempty"`
}

// BundleOmission records an artifact or field that was intentionally omitted
// (for example, unsafe output, missing source, or size cap).
type BundleOmission struct {
	Item   string `json:"item"`
	Reason string `json:"reason"`
}

// BundleSizeLimits bounds exported diagnostic data so bundles stay compact.
type BundleSizeLimits struct {
	MaxArtifactBytes int
	MaxTotalBytes    int
	MaxLogLines      int
	MaxLogBytes      int
	MaxConsoleBytes  int
	MaxDBRows        int
	MaxDiffBytes     int
	MaxEvents        int
	MaxStringBytes   int
	MaxCellRows      int
}

// DefaultBundleSizeLimits returns conservative size bounds for failure bundles.
func DefaultBundleSizeLimits() BundleSizeLimits {
	return BundleSizeLimits{
		MaxArtifactBytes: 256 * 1024,  // 256 KiB per artifact
		MaxTotalBytes:    1024 * 1024, // 1 MiB total bundle payload
		MaxLogLines:      300,
		MaxLogBytes:      128 * 1024,
		MaxConsoleBytes:  64 * 1024,
		MaxDBRows:        25,
		MaxDiffBytes:     64 * 1024,
		MaxEvents:        200,
		MaxStringBytes:   4096,
		MaxCellRows:      80,
	}
}

// FailureBundleManifest is the versioned, machine-readable root manifest of an
// agent-ready failure bundle.
type FailureBundleManifest struct {
	SchemaVersion    string                `json:"schema_version"`
	BundleID         string                `json:"bundle_id"`
	CreatedAt        string                `json:"created_at"`
	Status           string                `json:"status"`
	Classification   FailureClassification `json:"classification"`
	Scenario         BundleScenarioInfo    `json:"scenario"`
	Revision         BundleRevisionInfo    `json:"revision"`
	Invocation       BundleInvocationInfo  `json:"invocation"`
	Environment      BundleEnvironmentInfo `json:"environment"`
	Terminal         BundleTerminalInfo    `json:"terminal"`
	Timing           BundleTimingInfo      `json:"timing"`
	LastPassingStep  *BundleStepRef        `json:"last_passing_step,omitempty"`
	FailedStep       *BundleStepRef        `json:"failed_step,omitempty"`
	Expected         string                `json:"expected,omitempty"`
	Actual           string                `json:"actual,omitempty"`
	OriginalError    string                `json:"original_error"`
	CollectionErrors []string              `json:"collection_errors,omitempty"`
	Omissions        []BundleOmission      `json:"omissions,omitempty"`
	Artifacts        []BundleArtifact      `json:"artifacts,omitempty"`
}

// Validate checks schema version, required identity fields, and artifact paths.
func (m FailureBundleManifest) Validate() error {
	if m.SchemaVersion == "" {
		return fmt.Errorf("%w: missing schema_version", ErrInvalidBundleManifest)
	}
	if m.SchemaVersion != BundleSchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %q (expected %q)", ErrInvalidBundleManifest, m.SchemaVersion, BundleSchemaVersion)
	}
	if strings.TrimSpace(m.BundleID) == "" {
		return fmt.Errorf("%w: missing bundle_id", ErrInvalidBundleManifest)
	}
	if strings.TrimSpace(m.Scenario.ID) == "" {
		return fmt.Errorf("%w: missing scenario.id", ErrInvalidBundleManifest)
	}
	if strings.TrimSpace(m.Status) == "" {
		return fmt.Errorf("%w: missing status", ErrInvalidBundleManifest)
	}
	if m.Classification.Category == "" {
		return fmt.Errorf("%w: missing classification.category", ErrInvalidBundleManifest)
	}
	for _, a := range m.Artifacts {
		if err := validateArtifactRelPath(a.Path); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidBundleManifest, err)
		}
	}
	return nil
}

// validateArtifactRelPath ensures an artifact path is a clean, relative,
// forward-slash path that cannot escape the bundle directory.
func validateArtifactRelPath(rel string) error {
	if rel == "" {
		return errors.New("artifact path must not be empty")
	}
	if strings.ContainsRune(rel, '\\') || strings.ContainsRune(rel, 0) {
		return fmt.Errorf("artifact path %q contains disallowed characters", rel)
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) {
		return fmt.Errorf("artifact path %q must be relative", rel)
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("artifact path %q escapes bundle root", rel)
	}
	return nil
}

// WriteFailureBundle validates m and writes manifest.json and summary.md into
// bundleDir with owner-only permissions.
func WriteFailureBundle(bundleDir string, m FailureBundleManifest) error {
	return writeFailureBundle(bundleDir, m, nil)
}

func writeFailureBundle(bundleDir string, m FailureBundleManifest, san *Sanitizer) error {
	if m.SchemaVersion == "" {
		m.SchemaVersion = BundleSchemaVersion
	}
	if m.CreatedAt == "" {
		m.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if m.Status == "" {
		m.Status = "failed"
	}
	if m.Classification.Category == "" {
		m.Classification = FailureClassification{
			Category:   FailureCategoryUnknown,
			Confidence: "low",
			Summary:    "failure could not be classified from observable signals",
		}
	}
	if san != nil {
		m = sanitizeManifest(san, m)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(bundleDir, bundleDirMode); err != nil {
		return fmt.Errorf("creating failure bundle dir: %w", err)
	}

	summary := RenderFailureSummary(m)
	writeSummary := true
	if san != nil && san.IsUnsafe([]byte(summary)) {
		writeSummary = false
		m.Omissions = append(m.Omissions, BundleOmission{
			Item:   bundleSummaryFile,
			Reason: "unsafe output detected after sanitization; omitted",
		})
	}

	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling failure bundle manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')
	if san != nil && san.IsUnsafe(manifestBytes) {
		m = minimalSafeManifest(m)
		manifestBytes, err = json.MarshalIndent(m, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling redacted failure bundle manifest: %w", err)
		}
		manifestBytes = append(manifestBytes, '\n')
		if san.IsUnsafe(manifestBytes) {
			return errors.New("refusing to write unsafe failure bundle manifest")
		}
		writeSummary = false
	}
	if err := os.WriteFile(filepath.Join(bundleDir, bundleManifestFile), manifestBytes, bundleFileMode); err != nil {
		return fmt.Errorf("writing %s: %w", bundleManifestFile, err)
	}

	if writeSummary {
		if err := os.WriteFile(filepath.Join(bundleDir, bundleSummaryFile), []byte(summary), bundleFileMode); err != nil {
			return fmt.Errorf("writing %s: %w", bundleSummaryFile, err)
		}
	}
	return nil
}

func minimalSafeManifest(m FailureBundleManifest) FailureBundleManifest {
	return FailureBundleManifest{
		SchemaVersion: m.SchemaVersion,
		BundleID:      m.BundleID,
		CreatedAt:     m.CreatedAt,
		Status:        m.Status,
		Classification: FailureClassification{
			Category:   m.Classification.Category,
			Confidence: m.Classification.Confidence,
			Summary:    "[REDACTED: unsafe output detected]",
		},
		Scenario: BundleScenarioInfo{
			ID:          m.Scenario.ID,
			Suite:       m.Scenario.Suite,
			SeedProfile: m.Scenario.SeedProfile,
		},
		Timing:        m.Timing,
		OriginalError: "[REDACTED: unsafe output detected]",
		Omissions: append(m.Omissions, BundleOmission{
			Item:   bundleManifestFile,
			Reason: "unsafe output detected after sanitization; free-text fields redacted",
		}),
	}
}

// ReadFailureManifest loads and validates a failure bundle manifest.json file.
func ReadFailureManifest(manifestPath string) (FailureBundleManifest, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return FailureBundleManifest{}, err
	}
	var m FailureBundleManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return FailureBundleManifest{}, fmt.Errorf("parsing %s: %w", manifestPath, err)
	}
	if err := m.Validate(); err != nil {
		return FailureBundleManifest{}, err
	}
	return m, nil
}

// RenderFailureSummary formats a concise Markdown investigation summary so a
// fresh agent can triage the failure without the original conversation or host.
func RenderFailureSummary(m FailureBundleManifest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Failure Investigation Summary: %s\n\n", m.Scenario.ID)
	fmt.Fprintf(&b, "- **Schema version:** `%s`\n", m.SchemaVersion)
	fmt.Fprintf(&b, "- **Bundle ID:** `%s`\n", m.BundleID)
	fmt.Fprintf(&b, "- **Status:** `%s`\n", m.Status)
	fmt.Fprintf(&b, "- **Classification:** `%s` (confidence: %s)\n", m.Classification.Category, orDash(m.Classification.Confidence))
	if m.Classification.Summary != "" {
		fmt.Fprintf(&b, "- **Diagnosis:** %s\n", m.Classification.Summary)
	}
	if len(m.Classification.Signals) > 0 {
		fmt.Fprintf(&b, "- **Signals:** %s\n", strings.Join(m.Classification.Signals, "; "))
	}

	b.WriteString("\n## Scenario & Revision\n\n")
	fmt.Fprintf(&b, "- **Scenario ID:** `%s`\n", m.Scenario.ID)
	fmt.Fprintf(&b, "- **Recipe ID:** `%s`\n", orDash(m.Scenario.RecipeID))
	fmt.Fprintf(&b, "- **Suite:** `%s`\n", orDash(m.Scenario.Suite))
	fmt.Fprintf(&b, "- **Seed profile:** `%s`\n", orDash(string(m.Scenario.SeedProfile)))
	if m.Scenario.Description != "" {
		fmt.Fprintf(&b, "- **Description:** %s\n", m.Scenario.Description)
	}
	fmt.Fprintf(&b, "- **Git revision:** `%s` (%s)\n", orDash(m.Revision.GitCommit), orDash(m.Revision.GitDescribe))
	if m.Revision.GoVersion != "" {
		fmt.Fprintf(&b, "- **Go version:** `%s`\n", m.Revision.GoVersion)
	}
	if m.Revision.BinaryName != "" {
		fmt.Fprintf(&b, "- **Binary:** `%s` (sha256: `%s`)\n", m.Revision.BinaryName, orDash(m.Revision.BinarySHA))
	}

	b.WriteString("\n## Invocation, Environment & Terminal\n\n")
	fmt.Fprintf(&b, "- **Suite run ID:** `%s`\n", orDash(m.Invocation.SuiteRunID))
	fmt.Fprintf(&b, "- **Scenario run ID:** `%s` (index %d)\n", orDash(m.Invocation.ScenarioRunID), m.Invocation.Index)
	if len(m.Invocation.CommandArgs) > 0 {
		fmt.Fprintf(&b, "- **Args:** `%s`\n", strings.Join(m.Invocation.CommandArgs, " "))
	}
	fmt.Fprintf(&b, "- **Jenkins:** `%s` (version: `%s`)\n", orDash(m.Environment.JenkinsURL), orDash(m.Environment.JenkinsVersion))
	if m.Environment.Image != "" {
		fmt.Fprintf(&b, "- **Jenkins image:** `%s`\n", m.Environment.Image)
	}
	if m.Environment.FixtureVersion != "" {
		fmt.Fprintf(&b, "- **Fixture version:** `%s`\n", m.Environment.FixtureVersion)
	}
	if f := m.Environment.StartupFacts; f.StartupMode != "" {
		fmt.Fprintf(&b, "- **Jenkins startup:** `%s`\n", strings.TrimPrefix(f.logSuffix(), ", "))
	}
	if m.Environment.ContainerName != "" {
		fmt.Fprintf(&b, "- **Container:** `%s` (volume: `%s`)\n", m.Environment.ContainerName, orDash(m.Environment.VolumeName))
	}
	if m.Environment.OS != "" || m.Environment.Arch != "" {
		fmt.Fprintf(&b, "- **Platform:** `%s/%s`\n", orDash(m.Environment.OS), orDash(m.Environment.Arch))
	}
	fmt.Fprintf(&b, "- **Terminal:** `%dx%d` (`TERM=%s`, `COLORTERM=%s`, second_server=%t, has_editor=%t)\n",
		m.Terminal.Cols, m.Terminal.Rows, orDash(m.Terminal.Term), orDash(m.Terminal.ColorTerm), m.Terminal.SecondServer, m.Terminal.HasEditor)

	b.WriteString("\n## Timing\n\n")
	fmt.Fprintf(&b, "- **Started at:** `%s`\n", orDash(m.Timing.StartedAt))
	fmt.Fprintf(&b, "- **Failed at:** `%s`\n", orDash(m.Timing.FailedAt))
	fmt.Fprintf(&b, "- **Duration:** %dms (bundle collection: %dms)\n", m.Timing.DurationMS, m.Timing.CollectionMS)

	b.WriteString("\n## Failure Details\n\n")
	if m.LastPassingStep != nil {
		fmt.Fprintf(&b, "- **Last passing step:** #%d `%s:%s` (%s) %s\n",
			m.LastPassingStep.Seq, m.LastPassingStep.Kind, m.LastPassingStep.Name, orDash(m.LastPassingStep.At), m.LastPassingStep.Detail)
	} else {
		b.WriteString("- **Last passing step:** none recorded\n")
	}
	if m.FailedStep != nil {
		fmt.Fprintf(&b, "- **First failed step:** #%d `%s:%s` (%s) %s\n",
			m.FailedStep.Seq, m.FailedStep.Kind, m.FailedStep.Name, orDash(m.FailedStep.At), m.FailedStep.Detail)
	}
	if m.Expected != "" || m.Actual != "" {
		fmt.Fprintf(&b, "- **Expected:** %s\n", orDash(m.Expected))
		fmt.Fprintf(&b, "- **Actual:** %s\n", orDash(m.Actual))
	}
	fmt.Fprintf(&b, "- **Original error:** `%s`\n", orDash(m.OriginalError))

	if len(m.Artifacts) > 0 {
		b.WriteString("\n## Artifacts\n\n")
		b.WriteString("| Path | Category | Size (bytes) | Truncated | Redacted | Description |\n")
		b.WriteString("| --- | --- | ---: | :---: | :---: | --- |\n")
		for _, a := range m.Artifacts {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %t | %t | %s |\n",
				a.Path, a.Category, a.SizeBytes, a.Truncated, a.Redacted, a.Description)
		}
	}

	if len(m.Omissions) > 0 {
		b.WriteString("\n## Omissions\n\n")
		for _, o := range m.Omissions {
			fmt.Fprintf(&b, "- `%s`: %s\n", o.Item, o.Reason)
		}
	}

	if len(m.CollectionErrors) > 0 {
		b.WriteString("\n## Collection Errors\n\n")
		for _, ce := range m.CollectionErrors {
			fmt.Fprintf(&b, "- %s\n", ce)
		}
	}

	return b.String()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

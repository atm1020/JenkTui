package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxReproArchiveBytes matches ATM-55's maxFailureExportBytes (8 MiB).
	MaxReproArchiveBytes = 8 * 1024 * 1024
	// MaxReproArtifactBytes matches DefaultBundleSizeLimits().MaxArtifactBytes (256 KiB).
	MaxReproArtifactBytes = 256 * 1024
	// MaxReproArchiveEntries bounds zip entry counts against zip-bomb attacks.
	MaxReproArchiveEntries = 256
	// DefaultReproArtifactName is the artifact uploaded by .github/workflows/pr.yaml.
	DefaultReproArtifactName = "terminal-e2e-failure"
)

var (
	reproRepoPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	reproSHAPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reproShortSHAPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	reproIDPattern       = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// revisionMatches reports whether a recorded manifest commit (full 40-hex or
// abbreviated >=7-hex lowercase SHA) matches the lowercase prefix of full.
func revisionMatches(recorded, full string) bool {
	if !reproShortSHAPattern.MatchString(recorded) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(full), recorded)
}

// allowlistedExportFiles mirrors dev/e2e/failure_export.go exportBundleFiles.
var allowlistedExportFiles = map[string]bool{
	"manifest.json":              true,
	"summary.md":                 true,
	"events.json":                true,
	"screens/before.txt":         true,
	"screens/before.ansi":        true,
	"screens/failure.txt":        true,
	"screens/failure.ansi":       true,
	"screens/failure-cells.json": true,
	"screens/diff.txt":           true,
	"logs/jenktui.log":           true,
	"logs/jenkins.log":           true,
	"db/observations.json":       true,
	"jenkins/state.json":         true,
	"diagnostics/health.json":    true,
}

// ReproRef uniquely identifies a CI workflow failure to reproduce.
type ReproRef struct {
	Repo       string `json:"repo"`
	RunID      int64  `json:"run_id"`
	Attempt    int    `json:"attempt"`
	Revision   string `json:"revision"`
	ScenarioID string `json:"scenario_id,omitempty"`
	ArtifactID int64  `json:"artifact_id,omitempty"`
}

// Validate checks that all required identity fields are well-formed.
func (r ReproRef) Validate() error {
	if !reproRepoPattern.MatchString(r.Repo) {
		return fmt.Errorf("invalid repository %q: expected OWNER/REPO (pass --repo OWNER/REPO)", r.Repo)
	}
	if r.RunID <= 0 {
		return fmt.Errorf("invalid workflow run ID %d: must be positive (pass --run RUN_ID)", r.RunID)
	}
	if r.Attempt <= 0 {
		return fmt.Errorf("invalid run attempt %d: must be positive (pass --attempt N)", r.Attempt)
	}
	if !reproSHAPattern.MatchString(r.Revision) {
		return fmt.Errorf("invalid revision %q: expected full 40-character lowercase git commit SHA (pass --rev SHA)", r.Revision)
	}
	if r.ScenarioID != "" && !reproIDPattern.MatchString(r.ScenarioID) {
		return fmt.Errorf("invalid scenario ID %q: must match [A-Za-z0-9_.-]+", r.ScenarioID)
	}
	if r.ArtifactID < 0 {
		return fmt.Errorf("invalid artifact ID %d: must be non-negative", r.ArtifactID)
	}
	return nil
}

// WorkflowRun describes the resolved metadata for one GitHub Actions run attempt.
type WorkflowRun struct {
	Repo       string `json:"repo"`
	RunID      int64  `json:"run_id"`
	Attempt    int    `json:"attempt"`
	HeadSHA    string `json:"head_sha"`
	Conclusion string `json:"conclusion,omitempty"`
	HeadRepo   string `json:"head_repo,omitempty"`
}

// ArtifactMetadata describes a CI artifact before download.
type ArtifactMetadata struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	SizeBytes int64     `json:"size_bytes"`
	Expired   bool      `json:"expired"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	Repo      string    `json:"repo"`
	RunID     int64     `json:"run_id"`
	Attempt   int       `json:"attempt"`
	HeadSHA   string    `json:"head_sha"`
}

// ResolvedArtifact pairs the validated workflow run with the chosen artifact.
type ResolvedArtifact struct {
	Run      WorkflowRun      `json:"run"`
	Artifact ArtifactMetadata `json:"artifact"`
}

// ArtifactSource is a read-only, injectable CI artifact provider.
type ArtifactSource interface {
	GetRun(ctx context.Context, ref ReproRef) (WorkflowRun, error)
	ListArtifacts(ctx context.Context, ref ReproRef) ([]ArtifactMetadata, error)
	DownloadArtifact(ctx context.Context, ref ReproRef, artifact ArtifactMetadata) ([]byte, error)
}

// ResolveFailure resolves the exact repository, run, attempt, revision, and
// failure artifact, rejecting missing, expired, mismatched, or ambiguous evidence.
func ResolveFailure(ctx context.Context, src ArtifactSource, ref ReproRef, now time.Time) (ResolvedArtifact, error) {
	if err := ref.Validate(); err != nil {
		return ResolvedArtifact{}, err
	}
	if src == nil {
		return ResolvedArtifact{}, errors.New("no CI artifact source configured; pass --archive PATH for offline reproduction")
	}
	run, err := src.GetRun(ctx, ref)
	if err != nil {
		return ResolvedArtifact{}, fmt.Errorf("resolve workflow run %s run=%d attempt=%d: %w", ref.Repo, ref.RunID, ref.Attempt, err)
	}
	if run.Repo != ref.Repo {
		return ResolvedArtifact{}, fmt.Errorf("workflow run origin mismatch: recorded repo %q, requested %q", run.Repo, ref.Repo)
	}
	if run.RunID != ref.RunID {
		return ResolvedArtifact{}, fmt.Errorf("workflow run ID mismatch: recorded %d, requested %d", run.RunID, ref.RunID)
	}
	if run.Attempt != ref.Attempt {
		return ResolvedArtifact{}, fmt.Errorf("workflow attempt mismatch: recorded %d, requested %d (pass --attempt %d if intentional)", run.Attempt, ref.Attempt, run.Attempt)
	}
	if run.HeadSHA != ref.Revision {
		return ResolvedArtifact{}, fmt.Errorf("workflow revision mismatch: run %d attempt %d is at %s, requested %s", ref.RunID, ref.Attempt, run.HeadSHA, ref.Revision)
	}
	artifacts, err := src.ListArtifacts(ctx, ref)
	if err != nil {
		return ResolvedArtifact{}, fmt.Errorf("list artifacts for %s run=%d attempt=%d: %w", ref.Repo, ref.RunID, ref.Attempt, err)
	}
	var matches []ArtifactMetadata
	for _, a := range artifacts {
		if ref.ArtifactID > 0 {
			if a.ID == ref.ArtifactID {
				matches = append(matches, a)
			}
			continue
		}
		if a.Name == DefaultReproArtifactName {
			matches = append(matches, a)
		}
	}
	if len(matches) == 0 {
		if ref.ArtifactID > 0 {
			return ResolvedArtifact{}, fmt.Errorf("missing evidence: artifact ID %d not found in %s run=%d attempt=%d", ref.ArtifactID, ref.Repo, ref.RunID, ref.Attempt)
		}
		return ResolvedArtifact{}, fmt.Errorf("missing evidence: no %q artifact found in %s run=%d attempt=%d (check workflow logs or pass --artifact ID)", DefaultReproArtifactName, ref.Repo, ref.RunID, ref.Attempt)
	}
	if len(matches) > 1 {
		ids := make([]string, 0, len(matches))
		for _, m := range matches {
			ids = append(ids, strconv.FormatInt(m.ID, 10))
		}
		return ResolvedArtifact{}, fmt.Errorf("ambiguous evidence: %d matching artifacts (%s); pass --artifact ID to select one", len(matches), strings.Join(ids, ", "))
	}
	chosen := matches[0]
	if chosen.Expired || (!chosen.ExpiresAt.IsZero() && !now.IsZero() && !now.Before(chosen.ExpiresAt)) {
		return ResolvedArtifact{}, fmt.Errorf("expired evidence: artifact %q (id=%d) expired; rerun CI or supply a preserved --archive PATH", chosen.Name, chosen.ID)
	}
	if chosen.SizeBytes < 0 || chosen.SizeBytes > MaxReproArchiveBytes {
		return ResolvedArtifact{}, fmt.Errorf("oversized artifact %q (id=%d): %d bytes exceeds %d-byte limit", chosen.Name, chosen.ID, chosen.SizeBytes, MaxReproArchiveBytes)
	}
	if chosen.Repo != "" && chosen.Repo != ref.Repo {
		return ResolvedArtifact{}, fmt.Errorf("artifact origin mismatch: recorded repo %q, requested %q", chosen.Repo, ref.Repo)
	}
	if chosen.RunID != 0 && chosen.RunID != ref.RunID {
		return ResolvedArtifact{}, fmt.Errorf("artifact origin mismatch: recorded run %d, requested %d", chosen.RunID, ref.RunID)
	}
	if chosen.Attempt != 0 && chosen.Attempt != ref.Attempt {
		return ResolvedArtifact{}, fmt.Errorf("artifact origin mismatch: recorded attempt %d, requested %d", chosen.Attempt, ref.Attempt)
	}
	if chosen.HeadSHA != "" && chosen.HeadSHA != ref.Revision {
		return ResolvedArtifact{}, fmt.Errorf("artifact revision mismatch: recorded %s, requested %s", chosen.HeadSHA, ref.Revision)
	}
	return ResolvedArtifact{Run: run, Artifact: chosen}, nil
}

// ReproManifest is the subset of v1 failure-bundle manifest fields needed for
// validation, identity comparison, and replay reporting.
type ReproManifest struct {
	Schema   string `json:"schema_version"`
	BundleID string `json:"bundle_id"`
	Status   string `json:"status"`
	Scenario struct {
		ID          string `json:"id"`
		RecipeID    string `json:"recipe_id,omitempty"`
		Suite       string `json:"suite"`
		SeedProfile string `json:"seed_profile"`
	} `json:"scenario"`
	Revision struct {
		GitCommit   string `json:"git_commit,omitempty"`
		GitDescribe string `json:"git_describe,omitempty"`
		GoVersion   string `json:"go_version,omitempty"`
	} `json:"revision"`
	Environment struct {
		JenkinsURL     string `json:"jenkins_url,omitempty"`
		JenkinsVersion string `json:"jenkins_version,omitempty"`
		SeedProfile    string `json:"seed_profile,omitempty"`
		FixtureVersion string `json:"fixture_version,omitempty"`
		Image          string `json:"image,omitempty"`
		OS             string `json:"os,omitempty"`
		Arch           string `json:"arch,omitempty"`
	} `json:"environment"`
	Terminal struct {
		Cols         int    `json:"cols"`
		Rows         int    `json:"rows"`
		Term         string `json:"term,omitempty"`
		ColorTerm    string `json:"colorterm,omitempty"`
		SecondServer bool   `json:"second_server,omitempty"`
		HasEditor    bool   `json:"has_editor,omitempty"`
	} `json:"terminal"`
	FailedStep *struct {
		Seq    int    `json:"seq"`
		Kind   string `json:"kind"`
		Name   string `json:"name"`
		Detail string `json:"detail,omitempty"`
	} `json:"failed_step,omitempty"`
	Artifacts []struct {
		Path      string `json:"path"`
		Category  string `json:"category"`
		SizeBytes int64  `json:"size_bytes"`
		SHA256    string `json:"sha256,omitempty"`
		Truncated bool   `json:"truncated,omitempty"`
	} `json:"artifacts"`
}

// ExtractedBundle describes a validated and extracted CI failure bundle.
type ExtractedBundle struct {
	Dir      string        `json:"dir"`
	Bundle   string        `json:"bundle_prefix"`
	Manifest ReproManifest `json:"manifest"`
	Files    []string      `json:"files"`
}

// ValidateAndExtractArchive strictly validates a zip archive containing one or
// more ATM-55 exported failure bundles before writing any files to destDir.
func ValidateAndExtractArchive(data []byte, destDir string, ref ReproRef) (ExtractedBundle, error) {
	if len(data) == 0 {
		return ExtractedBundle{}, errors.New("empty failure bundle archive")
	}
	if len(data) > MaxReproArchiveBytes {
		return ExtractedBundle{}, fmt.Errorf("archive size %d bytes exceeds %d-byte limit", len(data), MaxReproArchiveBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ExtractedBundle{}, fmt.Errorf("invalid zip archive: %w", err)
	}
	if len(zr.File) > MaxReproArchiveEntries {
		return ExtractedBundle{}, fmt.Errorf("archive has %d entries (max %d)", len(zr.File), MaxReproArchiveEntries)
	}

	seen := make(map[string]bool, len(zr.File))
	bundles := make(map[string]map[string][]byte)
	var totalUncompressed int64

	for _, f := range zr.File {
		name := f.Name
		if err := validateArchiveEntryPath(name); err != nil {
			return ExtractedBundle{}, err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return ExtractedBundle{}, fmt.Errorf("archive entry %q is a symlink; refusing unsafe archive", name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return ExtractedBundle{}, fmt.Errorf("archive entry %q is not a regular file", name)
		}
		if seen[name] {
			return ExtractedBundle{}, fmt.Errorf("duplicate archive entry %q", name)
		}
		seen[name] = true

		prefix, rel, ok := splitBundleEntry(name)
		if !ok {
			return ExtractedBundle{}, fmt.Errorf("disallowed archive entry %q: not in ATM-55 failure bundle allowlist", name)
		}
		if f.UncompressedSize64 > MaxReproArtifactBytes {
			return ExtractedBundle{}, fmt.Errorf("archive entry %q uncompressed size %d exceeds %d-byte limit", name, f.UncompressedSize64, MaxReproArtifactBytes)
		}

		content, err := readZipEntryBounded(f, MaxReproArtifactBytes)
		if err != nil {
			return ExtractedBundle{}, fmt.Errorf("read archive entry %q: %w", name, err)
		}
		totalUncompressed += int64(len(content))
		if totalUncompressed > MaxReproArchiveBytes {
			return ExtractedBundle{}, fmt.Errorf("archive uncompressed content exceeds %d-byte limit", MaxReproArchiveBytes)
		}
		if bundles[prefix] == nil {
			bundles[prefix] = make(map[string][]byte)
		}
		bundles[prefix][rel] = content
	}

	prefix, files, manifest, err := selectValidatedBundle(bundles, ref)
	if err != nil {
		return ExtractedBundle{}, err
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return ExtractedBundle{}, fmt.Errorf("create bundle destination: %w", err)
	}
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return ExtractedBundle{}, fmt.Errorf("open bundle destination root: %w", err)
	}
	defer root.Close()

	extracted := make([]string, 0, len(files))
	for rel, content := range files {
		dir := path.Dir(rel)
		if dir != "." {
			if err := os.MkdirAll(filepath.Join(destDir, filepath.FromSlash(dir)), 0o700); err != nil {
				return ExtractedBundle{}, fmt.Errorf("create subdirectory %q: %w", dir, err)
			}
		}
		if err := root.WriteFile(rel, content, 0o600); err != nil {
			return ExtractedBundle{}, fmt.Errorf("write extracted file %q: %w", rel, err)
		}
		extracted = append(extracted, rel)
	}
	return ExtractedBundle{
		Dir:      destDir,
		Bundle:   prefix,
		Manifest: manifest,
		Files:    extracted,
	}, nil
}

func validateArchiveEntryPath(name string) error {
	if name == "" {
		return errors.New("archive contains empty entry name")
	}
	if strings.ContainsAny(name, "\\:\x00") {
		return fmt.Errorf("unsafe archive entry path %q: contains forbidden character", name)
	}
	if strings.HasPrefix(name, "/") {
		return fmt.Errorf("unsafe archive entry path %q: absolute path not allowed", name)
	}
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || !fs.ValidPath(trimmed) {
		return fmt.Errorf("unsafe archive entry path %q: invalid or traversal path", name)
	}
	return nil
}

// splitBundleEntry splits "<optional-prefix>/failure-bundle/<rel>" into prefix and rel.
// It accepts both "failure-bundle/manifest.json" and "<scenario>/failure-bundle/manifest.json",
// or direct root "manifest.json" if the zip was created inside the bundle directory itself.
func splitBundleEntry(name string) (prefix, rel string, ok bool) {
	if allowlistedExportFiles[name] {
		return ".", name, true
	}
	idx := strings.Index(name, "failure-bundle/")
	if idx < 0 {
		return "", "", false
	}
	if idx > 0 && name[idx-1] != '/' {
		return "", "", false
	}
	prefix = strings.TrimSuffix(name[:idx+len("failure-bundle")], "/")
	rel = name[idx+len("failure-bundle/"):]
	if !allowlistedExportFiles[rel] {
		return "", "", false
	}
	return prefix, rel, true
}

func readZipEntryBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("exceeds %d-byte limit", limit)
	}
	return data, nil
}

func selectValidatedBundle(bundles map[string]map[string][]byte, ref ReproRef) (string, map[string][]byte, ReproManifest, error) {
	if len(bundles) == 0 {
		return "", nil, ReproManifest{}, errors.New("missing evidence: archive contains no failure bundle")
	}
	type candidate struct {
		prefix   string
		files    map[string][]byte
		manifest ReproManifest
	}
	var valid []candidate
	for prefix, files := range bundles {
		raw, ok := files["manifest.json"]
		if !ok {
			return "", nil, ReproManifest{}, fmt.Errorf("missing manifest.json in bundle %q", prefix)
		}
		m, err := validateReproManifest(raw, files, ref.Revision)
		if err != nil {
			return "", nil, ReproManifest{}, fmt.Errorf("bundle %q: %w", prefix, err)
		}
		if ref.ScenarioID != "" && m.Scenario.ID != ref.ScenarioID {
			continue
		}
		valid = append(valid, candidate{prefix: prefix, files: files, manifest: m})
	}
	if len(valid) == 0 {
		if ref.ScenarioID != "" {
			return "", nil, ReproManifest{}, fmt.Errorf("missing evidence: scenario %q not found in archive", ref.ScenarioID)
		}
		return "", nil, ReproManifest{}, errors.New("missing evidence: no valid failure bundle found in archive")
	}
	if len(valid) > 1 {
		ids := make([]string, 0, len(valid))
		for _, v := range valid {
			ids = append(ids, v.manifest.Scenario.ID)
		}
		return "", nil, ReproManifest{}, fmt.Errorf("ambiguous evidence: archive contains %d failure bundles (%s); pass --scenario ID to select one", len(valid), strings.Join(ids, ", "))
	}
	return valid[0].prefix, valid[0].files, valid[0].manifest, nil
}

func validateReproManifest(raw []byte, files map[string][]byte, expectedSHA string) (ReproManifest, error) {
	if !utf8.Valid(raw) {
		return ReproManifest{}, errors.New("manifest.json is not valid UTF-8")
	}
	var m ReproManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return ReproManifest{}, fmt.Errorf("invalid manifest.json: %w", err)
	}
	if m.Schema != "1.0.0" {
		return ReproManifest{}, fmt.Errorf("unsupported manifest schema_version %q (want 1.0.0)", m.Schema)
	}
	if strings.TrimSpace(m.BundleID) == "" || strings.TrimSpace(m.Scenario.ID) == "" || m.Status != "failed" {
		return ReproManifest{}, errors.New("manifest must identify a failed bundle and scenario")
	}
	if expectedSHA != "" && m.Revision.GitCommit != "" && !revisionMatches(m.Revision.GitCommit, expectedSHA) {
		return ReproManifest{}, fmt.Errorf("manifest revision %s does not match requested %s", m.Revision.GitCommit, expectedSHA)
	}
	seen := make(map[string]bool, len(m.Artifacts))
	var total int64
	for _, a := range m.Artifacts {
		if !fs.ValidPath(a.Path) || a.Path == "." || strings.ContainsAny(a.Path, "\\:\x00") {
			return ReproManifest{}, fmt.Errorf("invalid manifest artifact path %q", a.Path)
		}
		if seen[a.Path] {
			return ReproManifest{}, fmt.Errorf("duplicate manifest artifact %q", a.Path)
		}
		seen[a.Path] = true
		if a.SizeBytes < 0 || a.SizeBytes > MaxReproArtifactBytes {
			return ReproManifest{}, fmt.Errorf("invalid manifest artifact size for %q", a.Path)
		}
		total += a.SizeBytes
		if total > MaxReproArchiveBytes {
			return ReproManifest{}, errors.New("manifest artifact sizes exceed archive limit")
		}
		if content, exists := files[a.Path]; exists {
			if int64(len(content)) != a.SizeBytes {
				return ReproManifest{}, fmt.Errorf("size mismatch for %q: archive has %d bytes, manifest records %d", a.Path, len(content), a.SizeBytes)
			}
			if a.SHA256 != "" {
				sum := sha256.Sum256(content)
				short := hex.EncodeToString(sum[:8])
				full := hex.EncodeToString(sum[:])
				if a.SHA256 != short && a.SHA256 != full {
					return ReproManifest{}, fmt.Errorf("integrity mismatch for %q: sha256 does not match manifest", a.Path)
				}
			}
		}
	}
	return m, nil
}

// GHArtifactSource implements read-only ArtifactSource via the gh CLI.
// It uses only GET requests and never writes to GitHub or prints credentials.
type GHArtifactSource struct{}

func (GHArtifactSource) GetRun(ctx context.Context, ref ReproRef) (WorkflowRun, error) {
	if err := ref.Validate(); err != nil {
		return WorkflowRun{}, err
	}
	endpoint := fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d", ref.Repo, ref.RunID, ref.Attempt)
	out, err := exec.CommandContext(ctx, "gh", "api", "--method", "GET", endpoint).Output()
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("gh api GET %s failed: %w", endpoint, err)
	}
	var payload struct {
		ID         int64  `json:"id"`
		Attempt    int    `json:"run_attempt"`
		HeadSHA    string `json:"head_sha"`
		Conclusion string `json:"conclusion"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		HeadRepository struct {
			FullName string `json:"full_name"`
		} `json:"head_repository"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return WorkflowRun{}, fmt.Errorf("parse workflow run response: %w", err)
	}
	return WorkflowRun{
		Repo:       payload.Repository.FullName,
		RunID:      payload.ID,
		Attempt:    payload.Attempt,
		HeadSHA:    payload.HeadSHA,
		Conclusion: payload.Conclusion,
		HeadRepo:   payload.HeadRepository.FullName,
	}, nil
}

func (GHArtifactSource) ListArtifacts(ctx context.Context, ref ReproRef) ([]ArtifactMetadata, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("repos/%s/actions/runs/%d/artifacts?per_page=100", ref.Repo, ref.RunID)
	out, err := exec.CommandContext(ctx, "gh", "api", "--method", "GET", endpoint).Output()
	if err != nil {
		return nil, fmt.Errorf("gh api GET %s failed: %w", endpoint, err)
	}
	var payload struct {
		Artifacts []struct {
			ID        int64     `json:"id"`
			Name      string    `json:"name"`
			SizeBytes int64     `json:"size_in_bytes"`
			Expired   bool      `json:"expired"`
			ExpiresAt time.Time `json:"expires_at"`
			Run       struct {
				ID      int64  `json:"id"`
				HeadSHA string `json:"head_sha"`
			} `json:"workflow_run"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return nil, fmt.Errorf("parse artifacts response: %w", err)
	}
	result := make([]ArtifactMetadata, 0, len(payload.Artifacts))
	for _, a := range payload.Artifacts {
		result = append(result, ArtifactMetadata{
			ID:        a.ID,
			Name:      a.Name,
			SizeBytes: a.SizeBytes,
			Expired:   a.Expired,
			ExpiresAt: a.ExpiresAt,
			Repo:      ref.Repo,
			RunID:     a.Run.ID,
			HeadSHA:   a.Run.HeadSHA,
		})
	}
	return result, nil
}

func (GHArtifactSource) DownloadArtifact(ctx context.Context, ref ReproRef, artifact ArtifactMetadata) ([]byte, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	if artifact.ID <= 0 {
		return nil, errors.New("invalid artifact ID")
	}
	endpoint := fmt.Sprintf("repos/%s/actions/artifacts/%d/zip", ref.Repo, artifact.ID)
	cmd := exec.CommandContext(ctx, "gh", "api", "--method", "GET", endpoint)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh api GET %s failed: %w", endpoint, err)
	}
	if len(out) > MaxReproArchiveBytes {
		return nil, fmt.Errorf("downloaded artifact size %d exceeds %d-byte limit", len(out), MaxReproArchiveBytes)
	}
	return out, nil
}

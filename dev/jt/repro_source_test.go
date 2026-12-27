package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testReproSHA = "0123456789abcdef0123456789abcdef01234567"

type fakeArtifactSource struct {
	run       WorkflowRun
	artifacts []ArtifactMetadata
	data      []byte
	err       error
}

func (f fakeArtifactSource) GetRun(context.Context, ReproRef) (WorkflowRun, error) {
	if f.err != nil {
		return WorkflowRun{}, f.err
	}
	return f.run, nil
}

func (f fakeArtifactSource) ListArtifacts(context.Context, ReproRef) ([]ArtifactMetadata, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.artifacts, nil
}

func (f fakeArtifactSource) DownloadArtifact(context.Context, ReproRef, ArtifactMetadata) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.data, nil
}

func makeTestRef() ReproRef {
	return ReproRef{
		Repo:     "atm1020/jenktui",
		RunID:    42,
		Attempt:  1,
		Revision: testReproSHA,
	}
}

func makeTestManifestJSON(t *testing.T, scenarioID, commit string, files map[string][]byte) []byte {
	t.Helper()
	type art struct {
		Path      string `json:"path"`
		Category  string `json:"category"`
		SizeBytes int64  `json:"size_bytes"`
		SHA256    string `json:"sha256"`
	}
	var arts []art
	for p, b := range files {
		if p == "manifest.json" {
			continue
		}
		sum := sha256.Sum256(b)
		arts = append(arts, art{
			Path:      p,
			Category:  "replay",
			SizeBytes: int64(len(b)),
			SHA256:    hex.EncodeToString(sum[:8]),
		})
	}
	raw, err := json.Marshal(map[string]any{
		"schema_version": "1.0.0",
		"bundle_id":      "b-1",
		"status":         "failed",
		"scenario": map[string]any{
			"id":           scenarioID,
			"suite":        "full",
			"seed_profile": "smoke",
		},
		"revision": map[string]any{
			"git_commit": commit,
		},
		"environment": map[string]any{
			"image":           "docker-jenkins-lts:latest",
			"fixture_version": "smoke sha256:" + strings.Repeat("a", 64),
			"jenkins_version": "2.492.1",
		},
		"terminal": map[string]any{
			"cols":      160,
			"rows":      45,
			"term":      "xterm-256color",
			"colorterm": "truecolor",
		},
		"failed_step": map[string]any{
			"seq":  3,
			"kind": "assert",
			"name": "replay-v1:build-header",
		},
		"artifacts": arts,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func makeZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReproRefValidate(t *testing.T) {
	if err := makeTestRef().Validate(); err != nil {
		t.Fatalf("expected valid ref, got %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*ReproRef)
	}{
		{"bad repo", func(r *ReproRef) { r.Repo = "not-a-repo" }},
		{"bad run", func(r *ReproRef) { r.RunID = 0 }},
		{"bad attempt", func(r *ReproRef) { r.Attempt = 0 }},
		{"short sha", func(r *ReproRef) { r.Revision = "deadbeef" }},
		{"bad scenario", func(r *ReproRef) { r.ScenarioID = "../evil" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := makeTestRef()
			tc.mutate(&ref)
			if err := ref.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestResolveFailure(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ref := makeTestRef()
	goodRun := WorkflowRun{Repo: ref.Repo, RunID: ref.RunID, Attempt: ref.Attempt, HeadSHA: ref.Revision}
	goodArt := ArtifactMetadata{
		ID: 100, Name: DefaultReproArtifactName, SizeBytes: 1024,
		ExpiresAt: now.Add(time.Hour), Repo: ref.Repo, RunID: ref.RunID, Attempt: ref.Attempt, HeadSHA: ref.Revision,
	}

	t.Run("exact match", func(t *testing.T) {
		got, err := ResolveFailure(context.Background(), fakeArtifactSource{run: goodRun, artifacts: []ArtifactMetadata{goodArt}}, ref, now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Artifact.ID != 100 {
			t.Fatalf("got artifact %d, want 100", got.Artifact.ID)
		}
	})

	t.Run("revision mismatch", func(t *testing.T) {
		bad := goodRun
		bad.HeadSHA = strings.Repeat("f", 40)
		if _, err := ResolveFailure(context.Background(), fakeArtifactSource{run: bad, artifacts: []ArtifactMetadata{goodArt}}, ref, now); err == nil || !strings.Contains(err.Error(), "revision mismatch") {
			t.Fatalf("want revision mismatch, got %v", err)
		}
	})

	t.Run("missing artifact", func(t *testing.T) {
		if _, err := ResolveFailure(context.Background(), fakeArtifactSource{run: goodRun}, ref, now); err == nil || !strings.Contains(err.Error(), "missing evidence") {
			t.Fatalf("want missing evidence, got %v", err)
		}
	})

	t.Run("ambiguous artifacts", func(t *testing.T) {
		a2 := goodArt
		a2.ID = 101
		if _, err := ResolveFailure(context.Background(), fakeArtifactSource{run: goodRun, artifacts: []ArtifactMetadata{goodArt, a2}}, ref, now); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("want ambiguous error, got %v", err)
		}
	})

	t.Run("expired artifact", func(t *testing.T) {
		exp := goodArt
		exp.Expired = true
		if _, err := ResolveFailure(context.Background(), fakeArtifactSource{run: goodRun, artifacts: []ArtifactMetadata{exp}}, ref, now); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("want expired error, got %v", err)
		}
	})
}

func TestValidateAndExtractArchive(t *testing.T) {
	ref := makeTestRef()
	events := []byte("[]")
	manifest := makeTestManifestJSON(t, "replay-build-navigation", ref.Revision, map[string][]byte{"events.json": events})

	t.Run("valid ATM-55 layout", func(t *testing.T) {
		data := makeZip(t, map[string][]byte{
			"01-replay/failure-bundle/manifest.json": manifest,
			"01-replay/failure-bundle/events.json":   events,
			"01-replay/failure-bundle/summary.md":    []byte("# summary\n"),
		})
		dest := filepath.Join(t.TempDir(), "bundle")
		got, err := ValidateAndExtractArchive(data, dest, ref)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Manifest.Scenario.ID != "replay-build-navigation" {
			t.Fatalf("unexpected scenario: %s", got.Manifest.Scenario.ID)
		}
		if _, err := os.Stat(filepath.Join(dest, "manifest.json")); err != nil {
			t.Fatalf("manifest not extracted: %v", err)
		}
	})

	t.Run("rejects path traversal", func(t *testing.T) {
		data := makeZip(t, map[string][]byte{"../evil.txt": []byte("nope")})
		if _, err := ValidateAndExtractArchive(data, t.TempDir(), ref); err == nil {
			t.Fatal("expected traversal rejection")
		}
	})

	t.Run("rejects symlink", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		hdr := &zip.FileHeader{Name: "failure-bundle/summary.md"}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("/etc/passwd"))
		_ = zw.Close()
		if _, err := ValidateAndExtractArchive(buf.Bytes(), t.TempDir(), ref); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink rejection, got %v", err)
		}
	})

	t.Run("rejects disallowed file", func(t *testing.T) {
		data := makeZip(t, map[string][]byte{
			"failure-bundle/manifest.json": manifest,
			"failure-bundle/run.sh":        []byte("echo evil"),
		})
		if _, err := ValidateAndExtractArchive(data, t.TempDir(), ref); err == nil || !strings.Contains(err.Error(), "disallowed") {
			t.Fatalf("expected disallowed file rejection, got %v", err)
		}
	})

	t.Run("rejects revision mismatch in manifest", func(t *testing.T) {
		other := ref
		other.Revision = strings.Repeat("b", 40)
		data := makeZip(t, map[string][]byte{
			"failure-bundle/manifest.json": manifest,
			"failure-bundle/events.json":   events,
		})
		if _, err := ValidateAndExtractArchive(data, t.TempDir(), other); err == nil || !strings.Contains(err.Error(), "revision") {
			t.Fatalf("expected revision mismatch, got %v", err)
		}
	})

	t.Run("accepts abbreviated manifest revision matching full prefix", func(t *testing.T) {
		shortManifest := makeTestManifestJSON(t, "replay-build-navigation", ref.Revision[:7], map[string][]byte{"events.json": events})
		data := makeZip(t, map[string][]byte{
			"failure-bundle/manifest.json": shortManifest,
			"failure-bundle/events.json":   events,
		})
		if _, err := ValidateAndExtractArchive(data, filepath.Join(t.TempDir(), "short"), ref); err != nil {
			t.Fatalf("expected 7-char manifest revision %s to match %s, got %v", ref.Revision[:7], ref.Revision, err)
		}
	})

	t.Run("rejects abbreviated manifest revision mismatches and too-short prefixes", func(t *testing.T) {
		cases := []struct {
			name     string
			manifest string
			wantRev  string
		}{
			{"different 7-char prefix", "deadbee", ref.Revision},
			{"same 7-char prefix different 8th char", ref.Revision[:7] + "f", ref.Revision},
			{"6-char prefix too short", ref.Revision[:6], ref.Revision},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := makeTestManifestJSON(t, "replay-build-navigation", tc.manifest, map[string][]byte{"events.json": events})
				data := makeZip(t, map[string][]byte{
					"failure-bundle/manifest.json": m,
					"failure-bundle/events.json":   events,
				})
				req := ref
				req.Revision = tc.wantRev
				if _, err := ValidateAndExtractArchive(data, t.TempDir(), req); err == nil || !strings.Contains(err.Error(), "revision") {
					t.Fatalf("expected revision mismatch for manifest %q vs %q, got %v", tc.manifest, tc.wantRev, err)
				}
			})
		}
	})

	t.Run("rejects hash mismatch", func(t *testing.T) {
		data := makeZip(t, map[string][]byte{
			"failure-bundle/manifest.json": manifest,
			"failure-bundle/events.json":   []byte("[{\"seq\":1}]"),
		})
		if _, err := ValidateAndExtractArchive(data, t.TempDir(), ref); err == nil || !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})

	t.Run("ambiguous bundles resolved by scenario flag", func(t *testing.T) {
		m2 := makeTestManifestJSON(t, "other-scenario", ref.Revision, map[string][]byte{"events.json": events})
		data := makeZip(t, map[string][]byte{
			"01/failure-bundle/manifest.json": manifest,
			"01/failure-bundle/events.json":   events,
			"02/failure-bundle/manifest.json": m2,
			"02/failure-bundle/events.json":   events,
		})
		if _, err := ValidateAndExtractArchive(data, t.TempDir(), ref); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("expected ambiguous error, got %v", err)
		}
		withScenario := ref
		withScenario.ScenarioID = "replay-build-navigation"
		got, err := ValidateAndExtractArchive(data, filepath.Join(t.TempDir(), "one"), withScenario)
		if err != nil {
			t.Fatalf("unexpected error with scenario filter: %v", err)
		}
		if got.Manifest.Scenario.ID != "replay-build-navigation" {
			t.Fatalf("got %s, want replay-build-navigation", got.Manifest.Scenario.ID)
		}
	})
}

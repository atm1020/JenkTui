package driver

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveAndLoadBaselineWithMetadata(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")

	dir := t.TempDir()
	base := filepath.Join(dir, "favorites-160x45")
	frame := ParseFrame(sampleDialogANSI())
	meta := SnapshotMetadata{
		Name:        "favorites-160x45",
		Region:      `dialog("Favorites")`,
		Theme:       "Catppuccin Mocha",
		Locale:      "en_US.UTF-8",
		Terminal:    "tmux-256color",
		TmuxVersion: "tmux 3.8",
	}

	// Refuses without explicit update=true.
	if err := SaveBaseline(base, meta, frame, sampleDynamicMasks(), false); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("expected ErrInvalidArg when update=false, got %v", err)
	}

	// Explicit local save succeeds.
	if err := SaveBaseline(base, meta, frame, sampleDynamicMasks(), true); err != nil {
		t.Fatalf("SaveBaseline: %v", err)
	}

	loaded, err := LoadBaseline(base)
	if err != nil {
		t.Fatalf("LoadBaseline: %v", err)
	}
	if loaded.Metadata.SchemaVersion != SnapshotSchemaVersion ||
		loaded.Metadata.Theme != "Catppuccin Mocha" ||
		loaded.Metadata.Locale != "en_US.UTF-8" ||
		loaded.Metadata.Terminal != "tmux-256color" ||
		loaded.Metadata.TmuxVersion != "tmux 3.8" ||
		loaded.Metadata.Width != frame.Width() ||
		loaded.Metadata.Height != frame.Height() ||
		len(loaded.Metadata.Masks) != 2 {
		t.Fatalf("unexpected loaded metadata: %+v", loaded.Metadata)
	}

	// Plain-text review file was also written.
	_, _, txtPath := BaselinePaths(base)
	if _, err := os.Stat(txtPath); err != nil {
		t.Fatalf("expected plain text baseline at %s: %v", txtPath, err)
	}
}

func TestCompareSnapshotRefusesUpdateInCI(t *testing.T) {
	t.Setenv("CI", "true")

	dir := t.TempDir()
	base := filepath.Join(dir, "favorites")
	frame := ParseFrame(sampleDialogANSI())

	_, err := CompareSnapshot(base, frame, SnapshotOptions{
		Name:   "favorites",
		Update: true,
	})
	if !errors.Is(err, ErrCIUpdateForbidden) {
		t.Fatalf("expected ErrCIUpdateForbidden, got %v", err)
	}

	metaPath, ansiPath, txtPath := BaselinePaths(base)
	for _, p := range []string{metaPath, ansiPath, txtPath} {
		if _, statErr := os.Stat(p); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("CI update must not write %s (stat err=%v)", p, statErr)
		}
	}
}

func TestIsCIEnvIgnoresJenkinsURL(t *testing.T) {
	for _, key := range ciEnvVars {
		t.Setenv(key, "")
	}
	t.Setenv("JENKINS_URL", "http://127.0.0.1:8080")
	if IsCIEnv() {
		t.Fatalf("expected JENKINS_URL alone not to trigger IsCIEnv")
	}

	dir := t.TempDir()
	base := filepath.Join(dir, "favorites")
	if err := SaveBaseline(base, SnapshotMetadata{Theme: "default"}, ParseFrame(sampleDialogANSI()), nil, true); err != nil {
		t.Fatalf("expected local SaveBaseline to succeed with JENKINS_URL set, got %v", err)
	}
}

func TestCompareSnapshotWritesMismatchEvidence(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")

	dir := t.TempDir()
	base := filepath.Join(dir, "favorites")
	evidDir := filepath.Join(dir, "evidence")
	exp := ParseFrame(sampleDialogANSI())

	if err := SaveBaseline(base, SnapshotMetadata{Theme: "default", Locale: "en_US.UTF-8"}, exp, sampleDynamicMasks(), true); err != nil {
		t.Fatalf("SaveBaseline: %v", err)
	}

	// Matching dynamic update passes.
	actOK := ParseFrame(strings.Replace(sampleDialogANSI(), "2m ago", "4h ago", 1))
	resOK, err := CompareSnapshot(base, actOK, SnapshotOptions{Name: "favorites", EvidenceDir: evidDir})
	if err != nil || !resOK.Match {
		t.Fatalf("expected masked match, got res=%+v err=%v", resOK, err)
	}

	// Intentional selection style mismatch fails and writes full evidence.
	actBad := ParseFrame(strings.Replace(sampleDialogANSI(), "\x1b[44;97;1mmobile-app\x1b[0m", "mobile-app", 1))
	resBad, err := CompareSnapshot(base, actBad, SnapshotOptions{Name: "favorites", EvidenceDir: evidDir})
	if !errors.Is(err, ErrSnapshotMismatch) {
		t.Fatalf("expected ErrSnapshotMismatch, got %v", err)
	}
	if resBad.Evidence == nil {
		t.Fatalf("expected evidence paths on mismatch")
	}
	for _, p := range []string{
		resBad.Evidence.ExpectedTxt,
		resBad.Evidence.ExpectedANSI,
		resBad.Evidence.ActualTxt,
		resBad.Evidence.ActualANSI,
		resBad.Evidence.DiffTxt,
		resBad.Evidence.DiffANSI,
		resBad.Evidence.SummaryJSON,
	} {
		data, readErr := os.ReadFile(p)
		if readErr != nil || len(data) == 0 {
			t.Fatalf("expected non-empty evidence file %s (err=%v, len=%d)", p, readErr, len(data))
		}
	}
	var summary struct {
		Result struct {
			Match      bool `json:"match"`
			StyleDiffs int  `json:"style_diffs"`
		} `json:"result"`
	}
	data, _ := os.ReadFile(resBad.Evidence.SummaryJSON)
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatalf("parsing summary.json: %v", err)
	}
	if summary.Result.Match || summary.Result.StyleDiffs != len("mobile-app") {
		t.Fatalf("unexpected summary.json payload: %s", string(data))
	}
}

func TestThemeFromConfigJSON(t *testing.T) {
	if got := ThemeFromConfigJSON(`{"theme":"Nord"}`); got != "Nord" {
		t.Fatalf("got %q, want Nord", got)
	}
	if got := ThemeFromConfigJSON(`{"poll_interval":3}`); got != "default" {
		t.Fatalf("got %q, want default", got)
	}
}

func TestLoadBaselineRejectsDimensionMismatch(t *testing.T) {
	for _, key := range ciEnvVars {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "mismatch")
	frame := ParseFrame(sampleDialogANSI())
	if err := SaveBaseline(base, SnapshotMetadata{Theme: "default"}, frame, nil, true); err != nil {
		t.Fatalf("SaveBaseline: %v", err)
	}
	metaPath, _, _ := BaselinePaths(base)
	data, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	var meta SnapshotMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	meta.Width++
	bad, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	if err := os.WriteFile(metaPath, bad, 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	if _, err := LoadBaseline(base); err == nil || !strings.Contains(err.Error(), "dimension mismatch") {
		t.Fatalf("expected dimension mismatch error, got %v", err)
	}
}

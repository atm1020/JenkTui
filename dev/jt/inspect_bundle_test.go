package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inspectFixture(t *testing.T, files map[string]string, mutate func(*inspectManifest)) string {
	t.Helper()
	dir := t.TempDir()
	m := inspectManifest{Schema: inspectSchema, ID: "picker-recording", Status: "failed"}
	m.Scenario.ID = "picker"
	m.Classification.Category = "assertion_failure"
	for name, content := range files {
		inspectTestFile(t, dir, name, content)
		digest := sha256.Sum256([]byte(content))
		m.Artifacts = append(m.Artifacts, inspectArtifact{Path: name, Size: int64(len(content)), SHA: hex.EncodeToString(digest[:8])})
	}
	if mutate != nil {
		mutate(&m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	inspectTestFile(t, dir, "manifest.json", string(data))
	return dir
}

func inspectTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInspectBundleRejectsInvalidManifest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*inspectManifest)
		want   string
	}{
		{"version", func(m *inspectManifest) { m.Schema = "2.0.0" }, "unsupported schema_version"},
		{"identity", func(m *inspectManifest) { m.Scenario.ID = "" }, "missing bundle, scenario"},
		{"traversal", func(m *inspectManifest) { m.Artifacts[0].Path = "screens/../outside" }, "invalid artifact path"},
		{"duplicate", func(m *inspectManifest) { m.Artifacts = append(m.Artifacts, m.Artifacts[0]) }, "duplicate artifact"},
		{"size", func(m *inspectManifest) { m.Artifacts[0].Size = inspectMaxArtifact + 1 }, "invalid artifact size"},
		{"total size", func(m *inspectManifest) {
			for _, name := range []string{"a", "b", "c", "d"} {
				m.Artifacts = append(m.Artifacts, inspectArtifact{Path: name, Size: inspectMaxArtifact})
			}
		}, "bundle limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := inspectFixture(t, map[string]string{"events.json": "[]"}, tc.mutate)
			b, err := openInspectBundle(dir)
			if b != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("openInspectBundle error = %v, want %q", err, tc.want)
			}
		})
	}
	for _, content := range []string{`{"schema_version":`, `{}` + "\xff", strings.Repeat(" ", inspectMaxArtifact+1)} {
		dir := t.TempDir()
		inspectTestFile(t, dir, "manifest.json", content)
		if _, err := openInspectBundle(dir); err == nil {
			t.Errorf("accepted corrupt or oversized manifest (%d bytes)", len(content))
		}
	}
}

func TestInspectBundleArtifact(t *testing.T) {
	const name = "screens/failure.ansi"
	dir := inspectFixture(t, map[string]string{name: "ok"}, nil)
	b, err := openInspectBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.root.Close() })
	if data, _, err := b.artifact(name); string(data) != "ok" || err != nil {
		t.Fatalf("read valid frame: %q, %v", data, err)
	}
	if _, _, err := b.artifact("events.json"); !errors.Is(err, errMissingObservation) {
		t.Fatalf("unlisted events: %v", err)
	}
	for _, tc := range []struct{ content, want string }{
		{"no", "checksum"}, {"bad", "size does not match"}, {strings.Repeat("a", inspectMaxArtifact+1), "256 KiB"},
	} {
		inspectTestFile(t, dir, name, tc.content)
		if _, _, err := b.artifact(name); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("artifact error = %v, want %q", err, tc.want)
		}
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.artifact(name); !errors.Is(err, errMissingObservation) {
		t.Fatalf("absent frame: %v", err)
	}
	outside := t.TempDir()
	inspectTestFile(t, outside, "frame", "ok")
	if err := os.Symlink(filepath.Join(outside, "frame"), filepath.Join(dir, name)); err != nil {
		t.Skipf("symlink not available: %v", err)
	}
	if _, _, err := b.artifact(name); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("symlink error = %v", err)
	}
}

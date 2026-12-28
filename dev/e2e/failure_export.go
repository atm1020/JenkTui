package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Export only fixed paths from genuine failed scenarios. Do not copy entire
// evidence trees: they may contain raw traces, logs and other debugging data.
var exportBundleFiles = []string{
	bundleManifestFile, bundleSummaryFile, bundleEventsFile,
	"screens/before.txt", "screens/before.ansi", "screens/failure.txt", "screens/failure.ansi",
	"screens/failure-cells.json", "screens/diff.txt", "logs/jenktui.log", "logs/jenkins.log",
	"db/observations.json", "jenkins/state.json", "diagnostics/health.json",
}

const maxFailureExportBytes = 8 * 1024 * 1024

func exportFailureBundles(evidence, output string, results []ScenarioResult, token string) (retErr error) {
	root, err := os.OpenRoot(evidence)
	if err != nil {
		return err
	}
	defer root.Close()
	limits := DefaultBundleSizeLimits()
	san := NewSanitizer(Sanitizer{Secrets: []string{token}})
	files := make(map[string][]byte)
	total := 0
	for _, result := range results {
		if result.status() != coverageFailed || result.EvidenceDir == "" {
			continue
		}
		rel, err := filepath.Rel(evidence, result.EvidenceDir)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("scenario evidence is outside suite evidence")
		}
		bundle := filepath.Join(rel, BundleDirName)
		bundleBytes := 0
		for _, name := range exportBundleFiles {
			file := filepath.Join(bundle, name)
			info, err := root.Lstat(file)
			if errors.Is(err, fs.ErrNotExist) {
				if name == bundleManifestFile {
					break // No bundle available for this failure.
				}
				continue
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > int64(limits.MaxArtifactBytes) {
				return fmt.Errorf("not a bounded regular failure-bundle file: %s", file)
			}
			data, err := root.ReadFile(file)
			if err != nil {
				return err
			}
			total += len(data)
			bundleBytes += len(data)
			if len(data) > limits.MaxArtifactBytes || total > maxFailureExportBytes || bundleBytes > limits.MaxTotalBytes+2*limits.MaxArtifactBytes || san.IsUnsafe(data) {
				return fmt.Errorf("refusing unsafe or oversized bundle export: %s", file)
			}
			if name == bundleManifestFile {
				var m FailureBundleManifest
				if json.Unmarshal(data, &m) != nil || m.Validate() != nil || m.Status != "failed" || m.Scenario.ID != result.ID {
					return fmt.Errorf("invalid failure-bundle manifest: %s", file)
				}
			}
			files[file] = data
		}
	}
	if len(files) == 0 {
		return nil
	}
	if err := os.Mkdir(output, 0o700); err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, os.RemoveAll(output))
		}
	}()
	for name, data := range files {
		dest := filepath.Join(output, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

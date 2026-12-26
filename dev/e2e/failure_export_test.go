package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestFailureBundleExport(t *testing.T) {
	for _, tc := range []struct {
		name, hazard    string
		pass, wantError bool
		wantBundle      bool
	}{
		{name: "failed", wantBundle: true},
		{name: "passed", pass: true},
		{name: "oversize", hazard: "oversize", wantError: true},
		{name: "sensitive", hazard: "sensitive", wantError: true},
		{name: "link", hazard: "link", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			evidence, output := filepath.Join(dir, "evidence"), filepath.Join(dir, "export")
			scenario := filepath.Join(evidence, "scenarios", "test-case")
			bundle := filepath.Join(scenario, BundleDirName)
			if err := WriteFailureBundle(bundle, FailureBundleManifest{BundleID: "test", Scenario: BundleScenarioInfo{ID: "test-case"}}); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{filepath.Join(evidence, "summary.json"), filepath.Join(scenario, "raw.log"), filepath.Join(bundle, "extra.log")} {
				if err := os.WriteFile(file, []byte("not for export"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			const syntheticSecret = "synthetic-test-secret"
			events := filepath.Join(bundle, bundleEventsFile)
			var err error
			switch tc.hazard {
			case "oversize":
				err = os.WriteFile(events, make([]byte, DefaultBundleSizeLimits().MaxArtifactBytes+1), 0o600)
			case "sensitive":
				err = os.WriteFile(events, []byte(syntheticSecret), 0o600)
			case "link":
				err = os.Symlink(filepath.Join(evidence, "summary.json"), events)
			}
			if err != nil {
				t.Fatal(err)
			}
			result := ScenarioResult{ID: "test-case", Passed: tc.pass, EvidenceDir: scenario}
			if err := exportFailureBundles(evidence, output, []ScenarioResult{result}, syntheticSecret); (err != nil) != tc.wantError {
				t.Fatalf("export error = %v, want error %v", err, tc.wantError)
			}
			if !tc.wantBundle {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("non-exportable result left output: %v", err)
				}
				return
			}
			files := 0
			err = filepath.WalkDir(output, func(path string, entry fs.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					files++
					if entry.Name() != bundleManifestFile && entry.Name() != bundleSummaryFile {
						t.Errorf("unexpected exported file %s", path)
					}
				}
				return err
			})
			if err != nil || files != 2 {
				t.Errorf("walk: files=%d, error=%v", files, err)
			}
		})
	}
}

package main

import "testing"

func TestFindArtifactByNameAndSHA256Hex(t *testing.T) {
	t.Parallel()
	arts := []jenkinsArtifact{
		{FileName: "test-results.json", RelativePath: "build/reports/test-results.json"},
		{FileName: "coverage.csv", RelativePath: "build/reports/coverage.csv"},
	}
	got, ok := findArtifactByName(arts, "coverage.csv")
	if !ok || got.RelativePath != "build/reports/coverage.csv" {
		t.Fatalf("unexpected lookup result: %+v ok=%v", got, ok)
	}
	if _, ok := findArtifactByName(arts, "missing.txt"); ok {
		t.Fatal("expected missing artifact not found")
	}
	if got := sha256Hex([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("unexpected sha256Hex(abc): %s", got)
	}
}

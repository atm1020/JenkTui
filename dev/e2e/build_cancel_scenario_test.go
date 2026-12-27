package main

import "testing"

func TestValidateIdleCancellableBaselineAndIsBuildRunning(t *testing.T) {
	t.Parallel()
	idle := triggerJob{
		FullName:        longScanJobPath,
		Buildable:       true,
		NextBuildNumber: 2,
		Builds:          []triggerBuild{{Number: 1, QueueID: 5, Result: "ABORTED"}},
	}
	if err := validateIdleCancellableBaseline(idle, longScanJobPath); err != nil {
		t.Fatalf("expected valid idle baseline, got %v", err)
	}
	if isBuildRunning(idle, 1) {
		t.Fatal("expected build #1 not running")
	}
	running := idle
	running.Builds = []triggerBuild{{Number: 2, QueueID: 6, Building: true}}
	if err := validateIdleCancellableBaseline(running, longScanJobPath); err == nil {
		t.Fatal("expected running build baseline to fail")
	}
	if !isBuildRunning(running, 2) {
		t.Fatal("expected build #2 running")
	}
}

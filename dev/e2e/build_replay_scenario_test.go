package main

import (
	"strings"
	"testing"
)

func TestValidateCompletedJobBaseline(t *testing.T) {
	t.Parallel()
	ok := triggerJob{
		FullName:        artifactJobPath,
		Buildable:       true,
		NextBuildNumber: 2,
		Builds:          []triggerBuild{{Number: 1, QueueID: 10, Result: "SUCCESS"}},
	}
	if err := validateCompletedJobBaseline(ok, artifactJobPath); err != nil {
		t.Fatalf("expected valid baseline, got %v", err)
	}
	bad := ok
	bad.Builds = []triggerBuild{{Number: 1, QueueID: 10, Building: true}}
	if err := validateCompletedJobBaseline(bad, artifactJobPath); err == nil {
		t.Fatal("expected unfinished build baseline to fail")
	}
}

func TestValidateTriggerPersistenceForJob(t *testing.T) {
	t.Parallel()
	jobURL := "http://127.0.0.1:8080" + artifactJobURLPath
	b1 := triggerBuild{Number: 2, QueueID: 21, Result: "SUCCESS"}
	b2 := triggerBuild{Number: 3, QueueID: 22, Result: "SUCCESS"}
	runs := []observedTriggerRun{
		{Job: artifactJobDisplay, URL: jobURL, Server: favoritesServerID, Build: "2", Status: "SUCCESS", EndTime: 100},
		{Job: artifactJobDisplay, URL: jobURL, Server: favoritesServerID, Build: "3", Status: "SUCCESS", EndTime: 200},
	}
	intents := []observedTriggerIntent{
		{URL: jobURL, Server: favoritesServerID, QueueID: 21, Build: "2", State: "resolved", ResolvedAt: 100},
		{URL: jobURL, Server: favoritesServerID, QueueID: 22, Build: "3", State: "resolved", ResolvedAt: 200},
	}
	if err := validateTriggerPersistenceForJob(runs, intents, jobURL, artifactJobDisplay, b1, 2); err != nil {
		t.Fatalf("expected b1 persistence valid: %v", err)
	}
	if err := validateTriggerPersistenceForJob(runs, intents, jobURL, artifactJobDisplay, b2, 2); err != nil {
		t.Fatalf("expected b2 persistence valid: %v", err)
	}
	if err := validateTriggerPersistenceForJob(runs, intents, jobURL, artifactJobDisplay, b2, 1); err == nil || !strings.Contains(err.Error(), "expected exactly 1") {
		t.Fatalf("expected count mismatch error, got %v", err)
	}
}

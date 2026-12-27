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
	nullQueueIntents := []observedTriggerIntent{
		{URL: jobURL, Server: favoritesServerID, QueueID: 0, Build: "2", State: "resolved", ResolvedAt: 100},
		{URL: jobURL, Server: favoritesServerID, QueueID: 0, Build: "3", State: "resolved", ResolvedAt: 200},
	}
	wrongQueueIntents := []observedTriggerIntent{
		{URL: jobURL, Server: favoritesServerID, QueueID: 21, Build: "2", State: "resolved", ResolvedAt: 100},
		{URL: jobURL, Server: favoritesServerID, QueueID: 99, Build: "3", State: "resolved", ResolvedAt: 200},
	}
	duplicateRuns := []observedTriggerRun{
		{Job: artifactJobDisplay, URL: jobURL, Server: favoritesServerID, Build: "3", Status: "SUCCESS", EndTime: 100},
		{Job: artifactJobDisplay, URL: jobURL, Server: favoritesServerID, Build: "3", Status: "SUCCESS", EndTime: 200},
	}
	duplicateIntents := []observedTriggerIntent{
		{URL: jobURL, Server: favoritesServerID, QueueID: 22, Build: "3", State: "resolved", ResolvedAt: 100},
		{URL: jobURL, Server: favoritesServerID, QueueID: 22, Build: "3", State: "resolved", ResolvedAt: 200},
	}
	cases := []struct {
		name             string
		runs             []observedTriggerRun
		intents          []observedTriggerIntent
		build            triggerBuild
		expectedCount    int
		allowZeroQueueID bool
		wantErrContains  string
	}{
		{name: "b1 exact match", runs: runs, intents: intents, build: b1, expectedCount: 2},
		{name: "b2 exact match", runs: runs, intents: intents, build: b2, expectedCount: 2},
		{name: "count mismatch", runs: runs, intents: intents, build: b2, expectedCount: 1, wantErrContains: "expected exactly 1"},
		{name: "null queue rejected when disallowed", runs: runs, intents: nullQueueIntents, build: b2, expectedCount: 2, allowZeroQueueID: false, wantErrContains: "allowZeroQueueID=false"},
		{name: "null queue accepted when allowed", runs: runs, intents: nullQueueIntents, build: b2, expectedCount: 2, allowZeroQueueID: true},
		{name: "wrong nonzero queue rejected even when null allowed", runs: runs, intents: wrongQueueIntents, build: b2, expectedCount: 2, allowZeroQueueID: true, wantErrContains: "allowZeroQueueID=true"},
		{name: "duplicate matching run rejected", runs: duplicateRuns, intents: intents, build: b2, expectedCount: 2, wantErrContains: "got 2"},
		{name: "duplicate matching intent rejected", runs: runs, intents: duplicateIntents, build: b2, expectedCount: 2, wantErrContains: "got 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateTriggerPersistenceForJob(tc.runs, tc.intents, jobURL, artifactJobDisplay, tc.build, tc.expectedCount, tc.allowZeroQueueID)
			if tc.wantErrContains == "" && err != nil {
				t.Fatalf("expected valid persistence, got %v", err)
			}
			if tc.wantErrContains != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErrContains)) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErrContains, err)
			}
		})
	}
}

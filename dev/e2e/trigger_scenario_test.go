package main

import "testing"

func TestTriggerCancellationMustNotChangeJenkins(t *testing.T) {
	before := triggerJob{FullName: favoritesJobPath, NextBuildNumber: 2, Builds: []triggerBuild{{Number: 1, Result: "SUCCESS"}}}
	if err := validateTriggerCancellation(before, before); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*triggerJob){
		"queued":        func(job *triggerJob) { job.InQueue = true },
		"allocated":     func(job *triggerJob) { job.NextBuildNumber++ },
		"new build":     func(job *triggerJob) { job.Builds = append([]triggerBuild{{Number: 2}}, job.Builds...) },
		"different job": func(job *triggerJob) { job.FullName = "mobile-app" },
	} {
		t.Run(name, func(t *testing.T) {
			after := before
			mutate(&after)
			if err := validateTriggerCancellation(before, after); err == nil {
				t.Fatal("accepted changed Jenkins state after cancelling")
			}
		})
	}
}

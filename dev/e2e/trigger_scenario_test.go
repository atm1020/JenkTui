package main

import (
	"strings"
	"testing"
)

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

func TestCorrelateTriggerBuild(t *testing.T) {
	before := triggerJob{FullName: favoritesJobPath, NextBuildNumber: 2, Builds: []triggerBuild{{Number: 1, QueueID: 9, Result: "SUCCESS"}}}
	const queueID = 10
	build := triggerBuild{Number: 2, QueueID: queueID, Building: true}
	after := before
	after.NextBuildNumber++
	after.Builds = append([]triggerBuild{build}, before.Builds...)
	if got, err := correlateTriggerBuild(before, after, queueID); err != nil || got != build {
		t.Fatalf("correlated build = %+v, %v; want %+v", got, err, build)
	}
	for name, mutate := range map[string]func(*triggerJob){
		"unrelated new build": func(job *triggerJob) { job.Builds[0].QueueID++ },
		"duplicate build":     func(job *triggerJob) { job.Builds = append([]triggerBuild{{Number: 3}}, job.Builds...) },
		"another queued run":  func(job *triggerJob) { job.InQueue = true },
		"extra allocation":    func(job *triggerJob) { job.NextBuildNumber++ },
	} {
		t.Run(name, func(t *testing.T) {
			current := after
			current.Builds = append([]triggerBuild(nil), after.Builds...)
			mutate(&current)
			if _, err := correlateTriggerBuild(before, current, queueID); err == nil {
				t.Fatal("accepted an unrelated or duplicate submission")
			}
		})
	}
	if got, err := correlateTriggerBuild(before, before, queueID); err != nil || got.Number != 0 {
		t.Fatalf("a stale success passed correlation: %+v, %v", got, err)
	}
}

func TestTriggerReceiptRequiresExactlyOneSubmission(t *testing.T) {
	const jobURL = "http://127.0.0.1" + favoritesJobURLPath
	const header = "server_id job_url queue_id\n--------- ------- --------\n"
	row := "local " + jobURL + " 10\n"
	if id, err := validateTriggerReceipt(header+row, jobURL); err != nil || id != 10 {
		t.Fatalf("receipt = %d, %v", id, err)
	}
	for name, rows := range map[string]string{
		"no receipt": "", "duplicate": row + row,
		"wrong server":     strings.Replace(row, "local", "local-b", 1),
		"wrong job":        strings.Replace(row, "mobile-app", "another-job", 1),
		"missing queue ID": strings.Replace(row, "10\n", "0\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validateTriggerReceipt(header+rows, jobURL); err == nil {
				t.Fatal("accepted an invalid trigger receipt")
			}
		})
	}
}

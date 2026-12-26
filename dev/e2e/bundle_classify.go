package main

import "github.com/atm1020/jenktui/dev/driver"

// ClassificationInput holds observable failure signals collected before teardown.
type ClassificationInput struct {
	OriginalError string
	DoctorReport  *driver.DoctorReport
	DoctorErr     error
	LogTail       string
	Events        []driver.RecordedEvent
	JenkinsState  jenkinsStateSnapshot
}

// ClassifyFailure infers a deterministic FailureClassification from observable
// signals. Full rule-based classification is added in Step d.
func ClassifyFailure(_ ClassificationInput) FailureClassification {
	return FailureClassification{
		Category:   FailureCategoryUnknown,
		Confidence: "low",
		Summary:    "failure could not be classified from observable signals",
	}
}

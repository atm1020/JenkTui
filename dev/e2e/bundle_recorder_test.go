package main

import (
	"context"
	"errors"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestScenarioContextRecordsPreconditionsActionsAndAssertions(t *testing.T) {
	t.Parallel()

	sc := &ScenarioContext{
		Scenario: Scenario{
			ID:          "rec-demo",
			RecipeID:    "recipe-rec-01",
			Suite:       "smoke",
			SeedProfile: SeedProfileSmoke,
		},
		envBackend: &fakeEnvBackend{},
	}

	if err := sc.VerifyBaseline(context.Background()); err != nil {
		t.Fatalf("VerifyBaseline: %v", err)
	}
	sc.RecordPrecondition("job-exists", "HTTP 200", "HTTP 200", nil)
	sc.RecordAssertion("footer-crumb", "admin.*home", "login", errors.New("mismatch"))

	events := sc.Recorder().Events()
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3", len(events))
	}
	if events[0].Kind != driver.EventPrecondition || events[0].Name != "verify_baseline" || events[0].Outcome != driver.OutcomeOK {
		t.Errorf("events[0]=%+v", events[0])
	}
	if events[1].Kind != driver.EventPrecondition || events[1].Name != "job-exists" || events[1].Outcome != driver.OutcomeOK {
		t.Errorf("events[1]=%+v", events[1])
	}
	if events[2].Kind != driver.EventAssert || events[2].Expected != "admin.*home" || events[2].Actual != "login" || events[2].Outcome != driver.OutcomeFailed {
		t.Errorf("events[2]=%+v", events[2])
	}

	lastOK := sc.Recorder().LastPassing()
	if lastOK == nil || lastOK.Name != "job-exists" {
		t.Fatalf("LastPassing()=%+v, want job-exists", lastOK)
	}
	firstFail := sc.Recorder().FirstFailed()
	if firstFail == nil || firstFail.Name != "footer-crumb" {
		t.Fatalf("FirstFailed()=%+v, want footer-crumb", firstFail)
	}
}

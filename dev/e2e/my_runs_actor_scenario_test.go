package main

import "testing"

func TestValidateTwoActorRows(t *testing.T) {
	rows := []actorRunRow{
		{Build: "2", Actor: "human", Server: "local", Status: "SUCCESS"},
		{Build: "3", Actor: "agent", Server: "local", Status: "SUCCESS"},
	}
	if err := validateTwoActorRows(rows, 2, 3); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := validateTwoActorRows(rows, 2, 99); err == nil {
		t.Fatal("expected mismatch error for missing agent build")
	}
}

func TestMyRunsAgentRowPattern(t *testing.T) {
	re := myRunsAgentRowPattern("webapp-build", 12, "Success")
	if !re.MatchString("DevTeam > Frontend > webapp-build     󰚩 #12       Success") {
		t.Fatal("expected pattern to match row with agent icon")
	}
	if re.MatchString("DevTeam > Frontend > webapp-build     agent #12       Success") {
		t.Fatal("expected pattern to require the agent icon")
	}
}

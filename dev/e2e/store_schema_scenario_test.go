package main

import "testing"

func TestValidateUpgradedV1Rows(t *testing.T) {
	rows := []actorRunRow{
		{Job: "legacy-alpha", Actor: "human", Status: "SUCCESS"},
		{Job: "legacy-beta", Actor: "human", Status: "FAILURE"},
	}
	if err := validateUpgradedV1Rows(rows); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	rows[1].Actor = "agent"
	if err := validateUpgradedV1Rows(rows); err == nil {
		t.Fatal("expected error when upgraded row actor is not human")
	}
}

package main

import (
	"strings"
	"testing"
)

func TestValidateParamJobIdle(t *testing.T) {
	ok := paramJobState{
		FullName:        allParamJobPath,
		Buildable:       true,
		NextBuildNumber: 1,
	}
	if err := validateParamJobIdle(ok, allParamJobPath); err != nil {
		t.Fatalf("expected idle job to pass, got %v", err)
	}

	busy := paramJobState{
		FullName:        allParamJobPath,
		Buildable:       true,
		NextBuildNumber: 2,
		Builds:          []paramBuild{{Number: 1, Building: true}},
	}
	if err := validateParamJobIdle(busy, allParamJobPath); err == nil {
		t.Fatal("expected building job to fail idle validation")
	}
}

func TestValidateParamJobUnchanged(t *testing.T) {
	before := paramJobState{FullName: allParamJobPath, NextBuildNumber: 2, Builds: []paramBuild{{Number: 1, Result: "SUCCESS"}}}
	if err := validateParamJobUnchanged(before, before); err != nil {
		t.Fatalf("expected identical state to pass, got %v", err)
	}
	after := before
	after.NextBuildNumber = 3
	if err := validateParamJobUnchanged(before, after); err == nil {
		t.Fatal("expected changed nextBuildNumber to fail")
	}
}

func TestValidateSubmittedParameters(t *testing.T) {
	got := map[string]string{
		"ENV":      "production",
		"FEATURES": "dark-mode",
	}
	want := map[string]string{
		"ENV":      "production",
		"FEATURES": "dark-mode",
	}
	if err := validateSubmittedParameters(got, want); err != nil {
		t.Fatalf("expected valid parameters to pass, got %v", err)
	}
	want["PLAN_SUMMARY"] = "UNAVAILABLE"
	if err := validateSubmittedParameters(got, want); err == nil || !strings.Contains(err.Error(), "PLAN_SUMMARY") {
		t.Fatalf("expected missing parameter error, got %v", err)
	}
	got["PLAN_SUMMARY"] = "other"
	if err := validateSubmittedParameters(got, want); err == nil || !strings.Contains(err.Error(), "PLAN_SUMMARY") {
		t.Fatalf("expected mismatched parameter error, got %v", err)
	}
}

func TestExtractBuildParameters(t *testing.T) {
	details := paramBuildDetails{
		Number: 1,
		Result: "SUCCESS",
		Actions: []paramBuildAction{
			{},
			{Parameters: []paramBuildValue{
				{Name: "APP_NAME", Value: "verify-app"},
				{Name: "NOTIFY_SLACK", Value: false},
			}},
		},
	}
	params := extractBuildParameters(details)
	if params["APP_NAME"] != "verify-app" || params["NOTIFY_SLACK"] != "false" {
		t.Fatalf("unexpected extracted parameters: %v", params)
	}
}

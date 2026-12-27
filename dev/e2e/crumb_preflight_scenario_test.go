package main

import (
	"strings"
	"testing"
)

func TestValidatePreflightRequests(t *testing.T) {
	t.Parallel()

	normal := []FaultProxyRequest{
		{Method: "GET", Path: strictCrumbPath, Status: 200, HasAuthHeader: true, HasCrumbHeader: false},
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/build", Status: 201, HasAuthHeader: true, HasCrumbHeader: true},
	}
	if err := validatePreflightRequests(normal, 200, "/build", false); err != nil {
		t.Fatalf("expected valid normal preflight to pass: %v", err)
	}

	malformed := []FaultProxyRequest{
		{Method: "GET", Path: malformedCrumbPath, Status: 404, HasAuthHeader: true},
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/build", Status: 201, HasAuthHeader: true},
	}
	if err := validatePreflightRequests(malformed, 200, "/build", false); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("expected malformed crumb path to fail, got %v", err)
	}

	duplicate := []FaultProxyRequest{
		{Method: "GET", Path: strictCrumbPath, Status: 200, HasAuthHeader: true},
		{Method: "GET", Path: strictCrumbPath, Status: 200, HasAuthHeader: true},
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/build", Status: 201, HasAuthHeader: true, HasCrumbHeader: true},
	}
	if err := validatePreflightRequests(duplicate, 200, "/build", false); err == nil || !strings.Contains(err.Error(), "exactly 1") {
		t.Fatalf("expected duplicate crumb GET to fail, got %v", err)
	}

	outOfOrder := []FaultProxyRequest{
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/build", Status: 201, HasAuthHeader: true, HasCrumbHeader: true},
		{Method: "GET", Path: strictCrumbPath, Status: 200, HasAuthHeader: true},
	}
	if err := validatePreflightRequests(outOfOrder, 200, "/build", false); err == nil || !strings.Contains(err.Error(), "before write POST") {
		t.Fatalf("expected out-of-order crumb GET to fail, got %v", err)
	}

	unavailable := []FaultProxyRequest{
		{Method: "GET", Path: strictCrumbPath, Status: 404, HasAuthHeader: true, HasCrumbHeader: false},
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/1/replay/run", Status: 302, HasAuthHeader: true, HasCrumbHeader: false},
	}
	if err := validatePreflightRequests(unavailable, 404, "/replay/run", true); err != nil {
		t.Fatalf("expected unavailable issuer crumbless replay to pass: %v", err)
	}

	withParams := []FaultProxyRequest{
		{Method: "GET", Path: strictCrumbPath, Status: 200, HasAuthHeader: true},
		{Method: "POST", Path: "/job/DevTeam/job/Frontend/job/mobile-app/buildWithParameters", Status: 201, HasAuthHeader: true, HasCrumbHeader: true},
	}
	if err := validatePreflightRequests(withParams, 200, "/build", false); err == nil {
		t.Fatal("expected /buildWithParameters not to match /build suffix")
	}

	summary := formatRequestMetadataSummary("test", normal)
	if !strings.Contains(summary, strictCrumbPath) || !strings.Contains(summary, "auth=true") || !strings.Contains(summary, "crumb=true") {
		t.Fatalf("unexpected summary: %q", summary)
	}
}

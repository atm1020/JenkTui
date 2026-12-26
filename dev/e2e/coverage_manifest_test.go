package main

import (
	"context"
	"strings"
	"testing"
)

const testCoverageManifest = `{"features":[{"id":"favorites","routes":[
	{"id":"direct","entry":"f","outcome":"Open Favorites"},
	{"id":"palette","entry":"P > Favorites","outcome":"Open Favorites"}
]}]}`

func TestCoverageManifestValidation(t *testing.T) {
	for _, tc := range []struct{ name, input, diagnostic string }{
		{"empty", `{}`, "no features"},
		{"unknown field", `{"feature":[]}`, "unknown field"},
		{"trailing object", testCoverageManifest + `{}`, "exactly one"},
		{"duplicate feature", `{"features":[{"id":"a","routes":[{"id":"b","entry":"key","outcome":"screen"}]},{"id":"a"}]}`, "duplicate coverage feature"},
		{"duplicate route", strings.Replace(testCoverageManifest, `"palette"`, `"direct"`, 1), "duplicate coverage route"},
		{"invalid route", strings.Replace(testCoverageManifest, `"palette"`, `"P/Favorites"`, 1), "invalid or duplicate coverage route"},
		{"missing outcome", strings.Replace(testCoverageManifest, `"Open Favorites"`, `""`, 1), "requires an entry and an outcome"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadCoverageManifest(strings.NewReader(tc.input)); err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("error = %v, want %q", err, tc.diagnostic)
			}
		})
	}
}

func TestCoverageRouteReferences(t *testing.T) {
	m, err := loadCoverageManifest(strings.NewReader(testCoverageManifest))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		routes     []string
		diagnostic string
	}{
		{"exact match", []string{"favorites/direct"}, ""},
		{"stale route", []string{"favorites/removed"}, "unknown coverage route"},
		{"duplicate route", []string{"favorites/direct", "favorites/direct"}, "repeats coverage route"},
		{"unmapped scenario", nil, "has no coverage routes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRegistry()
			reg.MustRegister(Scenario{ID: "test", Suite: "smoke", SeedProfile: SeedProfileSmoke, Routes: tc.routes,
				Run: func(context.Context, *ScenarioContext) error { return nil }})
			byRoute, err := m.scenariosByRoute(reg)
			if tc.diagnostic != "" {
				if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
					t.Fatalf("error = %v, want %q", err, tc.diagnostic)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(byRoute["favorites/direct"]) != 1 || len(byRoute["favorites/palette"]) != 0 {
				t.Fatalf("only the exact route should match: %v", byRoute)
			}
		})
	}
}

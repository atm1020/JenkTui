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

func TestDefaultCoverageRouteExamples(t *testing.T) {
	m, err := loadCoverageManifest(strings.NewReader(defaultCoverageRoutes))
	if err != nil {
		t.Fatal(err)
	}
	byRoute, err := m.scenariosByRoute(defaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		route     string
		wantIDs   []string
		wantSuite string
	}{
		{"favorites/open-key", []string{"favorites-lifecycle", "search-shortcuts-palette-scope"}, "smoke"},
		{"favorites/open-palette", []string{"search-shortcuts-palette-scope"}, "full"},
		{"favorites/open-scope-switch", []string{"search-shortcuts-palette-scope"}, "full"},
		{"trigger-and-my-runs/trigger-from-job", []string{"trigger-my-runs"}, "smoke"},
		{"trigger-and-my-runs/trigger-from-my-runs", nil, ""},
		{"trigger-and-my-runs/trigger-from-build", nil, ""},
	} {
		got, ok := byRoute[tc.route]
		if !ok || len(got) != len(tc.wantIDs) {
			t.Errorf("unexpected registration for %s: %v", tc.route, got)
			continue
		}
		for i, wantID := range tc.wantIDs {
			if got[i].ID != wantID {
				t.Errorf("%s[%d].ID = %q, want %q", tc.route, i, got[i].ID, wantID)
			}
		}
		if len(got) > 0 && got[0].Suite != tc.wantSuite {
			t.Errorf("%s[0].Suite = %q, want %q", tc.route, got[0].Suite, tc.wantSuite)
		}
	}
}

func TestCoverageManifestValidation(t *testing.T) {
	for _, tc := range []struct{ name, input, diagnostic string }{
		{"empty", `{}`, "no features"},
		{"unknown field", `{"feature":[]}`, "unknown field"},
		{"trailing object", testCoverageManifest + `{}`, "exactly one"},
		{"duplicate feature", `{"features":[{"id":"a","routes":[{"id":"b","entry":"key","outcome":"screen"}]},{"id":"a"}]}`, "duplicate coverage feature"},
		{"duplicate route", strings.Replace(testCoverageManifest, `"palette"`, `"direct"`, 1), "duplicate coverage route"},
		{"invalid route", strings.Replace(testCoverageManifest, `"palette"`, `"P/Favorites"`, 1), "invalid or duplicate coverage route"},
		{"invalid entry point", strings.Replace(testCoverageManifest, `"f"`, `"f\nP"`, 1), "invalid entry point"},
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
			reg.MustRegister(Scenario{
				ID: "test", Suite: "smoke", SeedProfile: SeedProfileSmoke, Routes: tc.routes,
				Run: func(context.Context, *ScenarioContext) error { return nil },
			})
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

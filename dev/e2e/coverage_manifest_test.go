package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testCoverageManifest = `{"features":[{"id":"favorites","routes":[
	{"id":"direct","entry":"f","outcome":"Open Favorites"},
	{"id":"palette","entry":"P > Favorites","outcome":"Open Favorites"}
]}]}`

func TestDefaultCoverageMatchesRecipesAndRegistry(t *testing.T) {
	m, err := loadCoverageManifest(strings.NewReader(defaultCoverageRoutes))
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir("../../.agents/skills/verify-jenktui/features")
	if err != nil {
		t.Fatal(err)
	}
	var recipes []string
	for _, file := range files {
		if !file.IsDir() && file.Name() != "README.md" && filepath.Ext(file.Name()) == ".md" {
			recipes = append(recipes, strings.TrimSuffix(file.Name(), ".md"))
		}
	}
	features := make([]string, 0, len(m.Features))
	for _, feature := range m.Features {
		features = append(features, feature.ID)
	}
	slices.Sort(features)
	if !slices.Equal(features, recipes) {
		t.Fatalf("coverage features = %v, live recipes = %v", features, recipes)
	}
	byRoute, err := m.scenariosByRoute(defaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ route, scenario string }{
		{"favorites/open-key", "favorites-lifecycle"},
		{"favorites/open-palette", ""},
		{"favorites/open-scope-switch", ""},
		{"trigger-and-my-runs/trigger-from-job", "trigger-my-runs"},
		{"trigger-and-my-runs/trigger-from-my-runs", ""},
		{"trigger-and-my-runs/trigger-from-build", ""},
	} {
		got, ok := byRoute[tc.route]
		if !ok || (tc.scenario == "" && len(got) != 0) ||
			(tc.scenario != "" && (len(got) != 1 || got[0].ID != tc.scenario || got[0].Suite != "smoke")) {
			t.Errorf("unexpected registration for %s: %v", tc.route, got)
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

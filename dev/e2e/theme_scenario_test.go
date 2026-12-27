package main

import (
	"testing"
)

func TestThemeScenarioRegisteredWithExpectedRoutes(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	selected, err := reg.Select(Selection{ScenarioIDs: []string{scenarioThemeSelectorControls}})
	if err != nil || len(selected) != 1 {
		t.Fatalf("Select(%q) = %v, %v; want 1 scenario", scenarioThemeSelectorControls, selected, err)
	}
	sc := selected[0]
	if sc.Suite != "full" {
		t.Fatalf("suite = %q, want %q", sc.Suite, "full")
	}
	wantRoutes := map[string]bool{
		"home-theme-help/theme-key":     false,
		"home-theme-help/theme-palette": false,
		"home-theme-help/theme-restart": false,
		"command-palette/open-key":      false,
	}
	for _, r := range sc.Routes {
		if _, exists := wantRoutes[r]; !exists {
			t.Fatalf("unexpected route %q in %s", r, scenarioThemeSelectorControls)
		}
		wantRoutes[r] = true
	}
	for r, seen := range wantRoutes {
		if !seen {
			t.Fatalf("missing route %q in %s", r, scenarioThemeSelectorControls)
		}
	}
}

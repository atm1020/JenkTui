package main

import (
	"testing"
)

func TestHelpPaletteScenarioRegisteredWithExpectedRoutes(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	selected, err := reg.Select(Selection{ScenarioIDs: []string{scenarioHelpPaletteControls}})
	if err != nil || len(selected) != 1 {
		t.Fatalf("Select(%q) = %v, %v; want 1 scenario", scenarioHelpPaletteControls, selected, err)
	}
	sc := selected[0]
	if sc.Suite != "full" {
		t.Fatalf("suite = %q, want %q", sc.Suite, "full")
	}
	wantRoutes := map[string]bool{
		"home-theme-help/help-key":           false,
		"home-theme-help/help-palette":       false,
		"command-palette/open-key":           false,
		"command-palette/input-capture":      false,
		"command-palette/empty-filter":       false,
		"command-palette/notification-style": false,
		"job-and-build/build-help":           false,
	}
	for _, r := range sc.Routes {
		if _, exists := wantRoutes[r]; !exists {
			t.Fatalf("unexpected route %q in %s", r, scenarioHelpPaletteControls)
		}
		wantRoutes[r] = true
	}
	for r, seen := range wantRoutes {
		if !seen {
			t.Fatalf("missing route %q in %s", r, scenarioHelpPaletteControls)
		}
	}
}

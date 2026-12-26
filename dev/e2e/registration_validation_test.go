package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func defaultRegistry() *Registry {
	reg := NewRegistry()
	if err := registerDefaultScenarios(reg); err != nil {
		panic(err)
	}
	return reg
}

func TestDuplicateScenarioRegistration(t *testing.T) {
	sc := defaultRegistry().List()[0]
	reg := testRegistry(t, sc)
	if err := reg.Register(sc); err == nil || !strings.Contains(err.Error(), `scenario "`+sc.ID+`" is already registered`) {
		t.Fatalf("duplicate registration error = %v", err)
	}
}

func TestValidateRegistrationsCLI(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		reg  *Registry
		code int
		want string
	}{
		{"checkout", []string{"-validate"}, defaultRegistry(), 0, "scenario registrations valid"},
		{"removed scenario", []string{"-validate"}, NewRegistry(), 1, `scenario "favorites-lifecycle" from coverage_baseline.json is unregistered`},
		{"conflicting flag", []string{"-validate", "-list"}, defaultRegistry(), 2, "must be used alone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			deps := cliDeps{repoRoot: "../..", builder: func(context.Context, string, string) (string, error) {
				t.Fatal("offline validation tried to build the app")
				return "", nil
			}}
			if code := runCLIWithDeps(t.Context(), tc.args, tc.reg, deps, &out, &stderr); code != tc.code || !strings.Contains(out.String()+stderr.String(), tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d and %q", code, out.String(), stderr.String(), tc.code, tc.want)
			}
		})
	}
}

func TestCoverageBaselineValidation(t *testing.T) {
	const direct, palette = "favorites/direct", "favorites/palette"
	for _, tc := range []struct {
		name   string
		change func(*coverageManifest, *coverageBaseline, *Scenario, fstest.MapFS)
		want   string
	}{
		{name: "valid migration backlog"},
		{"unknown feature", func(_ *coverageManifest, _ *coverageBaseline, _ *Scenario, f fstest.MapFS) {
			delete(f, recipeDir+"/favorites.md")
		}, `unknown coverage feature "favorites"`},
		{"new unaccounted route", func(m *coverageManifest, _ *coverageBaseline, _ *Scenario, _ fstest.MapFS) {
			m.Features[0].Routes = append(m.Features[0].Routes, coverageRoute{ID: "new-key", Entry: "k", Outcome: "Open Favorites"})
		}, `unaccounted route "favorites/new-key"; register a scenario`},
		{"stale gap", func(m *coverageManifest, _ *coverageBaseline, _ *Scenario, _ fstest.MapFS) {
			m.Features[0].Routes = m.Features[0].Routes[:1]
		}, `stale migration gap "favorites/palette"`},
		{"covered gap", func(_ *coverageManifest, b *coverageBaseline, sc *Scenario, _ fstest.MapFS) {
			b.Registrations[0].Routes = []string{direct, palette}
			sc.Routes = []string{direct, palette}
		}, `migration gap "favorites/palette" is now mapped by scenario "favorites"`},
		{"silently lost smoke membership", func(_ *coverageManifest, _ *coverageBaseline, sc *Scenario, _ fstest.MapFS) {
			sc.Suite = FullSuiteName
		}, `scenario "favorites" suite "full" differs`},
		{"duplicate inventory id", func(_ *coverageManifest, b *coverageBaseline, _ *Scenario, _ fstest.MapFS) {
			b.Registrations = append(b.Registrations, b.Registrations[0])
		}, `scenario "favorites" repeats`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := loadCoverageManifest(strings.NewReader(testCoverageManifest))
			if err != nil {
				t.Fatal(err)
			}
			b := coverageBaseline{
				Registrations: []baselineRegistration{{Scenario: "favorites", Suite: DefaultSuiteName, Routes: []string{direct}}},
				MigrationGaps: []string{palette},
			}
			sc := Scenario{ID: "favorites", Suite: "smoke", SeedProfile: SeedProfileSmoke, Routes: []string{direct}, Run: noopRun}
			files := fstest.MapFS{recipeDir + "/favorites.md": {}, recipeDir + "/README.md": {}}
			if tc.change != nil {
				tc.change(&m, &b, &sc, files)
			}
			reg := testRegistry(t, sc)
			if err := b.validate(files, m, reg); (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("validation error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRegistrationFixtureMetadata(t *testing.T) {
	for _, tc := range []struct {
		name  string
		suite string
		seed  SeedProfile
		want  string
	}{
		{"missing seed", DefaultSuiteName, "", "must declare a seed profile"},
		{"invalid seed", DefaultSuiteName, "unsupported", "unsupported seed profile"},
		{"missing suite", "", SeedProfileSmoke, "invalid suite"},
		{"unknown suite", "typo", SeedProfileSmoke, "invalid suite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := defaultRegistry().List()[0]
			sc.Suite, sc.SeedProfile = tc.suite, tc.seed
			reg := NewRegistry()
			err := reg.Register(sc)
			if err == nil {
				err = validateDefaultRegistrations(os.DirFS("../.."), reg)
			}
			if err == nil || !strings.Contains(err.Error(), sc.ID) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validation error = %v, want scenario ID and %q", err, tc.want)
			}
		})
	}
}

func TestCoverageBaselineRejectsLostSharedMapping(t *testing.T) {
	reg := NewRegistry()
	for _, sc := range defaultRegistry().List() {
		if sc.ID == "trigger-my-runs" {
			// These routes are still covered by other scenarios.
			sc.Routes = sc.Routes[3:]
		}
		if err := reg.Register(sc); err != nil {
			t.Fatal(err)
		}
	}
	if err := validateDefaultRegistrations(os.DirFS("../.."), reg); err == nil || !strings.Contains(err.Error(), `scenario "trigger-my-runs" mapping differs`) {
		t.Fatalf("validation error = %v", err)
	}
}

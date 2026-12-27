package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"
)

const recipeDir = ".agents/skills/verify-jenktui/features"

// The baseline makes removed registrations, removed routes, and new gaps
// visible in review independently of the executable registry and catalog.
type coverageBaseline struct {
	Registrations []baselineRegistration `json:"registrations"`
	MigrationGaps []string               `json:"migration_gaps"`
}

type baselineRegistration struct {
	Scenario string   `json:"scenario"`
	Suite    string   `json:"suite"`
	Routes   []string `json:"routes"`
}

//go:embed coverage_baseline.json
var defaultCoverageBaseline string

func validateDefaultRegistrations(repo fs.FS, reg *Registry) error {
	m, err := loadCoverageManifest(strings.NewReader(defaultCoverageRoutes))
	if err != nil {
		return err
	}
	baseline, err := loadCoverageBaseline(strings.NewReader(defaultCoverageBaseline))
	if err != nil {
		return err
	}
	now := time.Now()
	for _, sc := range reg.List() {
		if err := sc.SeedProfile.validate(); err != nil {
			return fmt.Errorf("scenario %q: %w", sc.ID, err)
		}
		if err := sc.validateException(now); err != nil {
			return err
		}
		if err := sc.validateSkippedChecks(now); err != nil {
			return err
		}
	}
	if err := baseline.validate(repo, m, reg); err != nil {
		return err
	}
	for _, suite := range []string{DefaultSuiteName, FullSuiteName} {
		if _, err := reg.Select(Selection{Suite: suite}); err != nil {
			return fmt.Errorf("suite %q has no valid selection; check registered membership and seed profiles: %w", suite, err)
		}
	}
	return nil
}

func loadCoverageBaseline(r io.Reader) (coverageBaseline, error) {
	var baseline coverageBaseline
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&baseline); err != nil {
		return baseline, fmt.Errorf("decode coverage baseline: %w", err)
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return baseline, fmt.Errorf("coverage baseline must contain exactly one JSON object")
	}
	return baseline, nil
}

func (b coverageBaseline) validate(repo fs.FS, m coverageManifest, reg *Registry) error {
	if err := validateRecipeFeatures(repo, m); err != nil {
		return err
	}
	byRoute, err := m.scenariosByRoute(reg)
	if err != nil {
		return err
	}

	inventoried := make(map[string]bool)
	for _, entry := range b.Registrations {
		if inventoried[entry.Scenario] {
			return fmt.Errorf("scenario %q repeats in coverage_baseline.json; keep one registration", entry.Scenario)
		}
		inventoried[entry.Scenario] = true
		sc, ok := reg.byID[entry.Scenario]
		if !ok {
			return fmt.Errorf("scenario %q from coverage_baseline.json is unregistered; restore it or document and review its replacement", entry.Scenario)
		}
		if sc.Suite != entry.Suite {
			return fmt.Errorf("scenario %q suite %q differs from coverage_baseline.json (%q); restore membership or review and update the baseline", sc.ID, sc.Suite, entry.Suite)
		}
		if !sameRoutes(sc.Routes, entry.Routes) {
			return fmt.Errorf("scenario %q mapping differs from coverage_baseline.json (registered %v, baseline %v); restore the routes or review and update both mappings", sc.ID, sc.Routes, entry.Routes)
		}
	}
	for _, sc := range reg.List() {
		if !inventoried[sc.ID] {
			return fmt.Errorf("scenario %q is missing from coverage_baseline.json; record its exact routes", sc.ID)
		}
	}

	gaps := make(map[string]bool)
	for _, id := range b.MigrationGaps {
		if gaps[id] {
			return fmt.Errorf("migration gap %q repeats in coverage_baseline.json; remove the duplicate", id)
		}
		gaps[id] = true
		scenarios, ok := byRoute[id]
		if !ok {
			return fmt.Errorf("stale migration gap %q; restore the catalog route or remove the retired entry from coverage_baseline.json", id)
		}
		if len(scenarios) != 0 {
			return fmt.Errorf("migration gap %q is now mapped by scenario %q; remove the gap from coverage_baseline.json", id, scenarios[0].ID)
		}
	}
	for _, feature := range m.Features {
		for _, route := range feature.Routes {
			id := feature.ID + "/" + route.ID
			if len(byRoute[id]) == 0 && !gaps[id] {
				return fmt.Errorf("unaccounted route %q; register a scenario for it (migration_gaps is the existing backlog)", id)
			}
		}
	}
	return nil
}

func validateRecipeFeatures(repo fs.FS, m coverageManifest) error {
	files, err := fs.ReadDir(repo, recipeDir)
	if err != nil {
		return fmt.Errorf("read live recipes: %w", err)
	}
	var recipes []string
	for _, file := range files {
		if !file.IsDir() && file.Name() != "README.md" && strings.HasSuffix(file.Name(), ".md") {
			recipes = append(recipes, strings.TrimSuffix(file.Name(), ".md"))
		}
	}
	features := make(map[string]bool)
	for _, feature := range m.Features {
		if !slices.Contains(recipes, feature.ID) {
			return fmt.Errorf("unknown coverage feature %q; use the live recipe's file stem in coverage_routes.json", feature.ID)
		}
		features[feature.ID] = true
	}
	for _, recipe := range recipes {
		if !features[recipe] {
			return fmt.Errorf("live recipe %q is missing from coverage_routes.json; catalog its routes", recipe)
		}
	}
	return nil
}

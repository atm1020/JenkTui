package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// A route ID is feature/entry. The feature ID is also the live recipe's file stem.
type coverageFeature struct {
	ID     string          `json:"id"`
	Routes []coverageRoute `json:"routes"`
}

type coverageRoute struct {
	ID      string `json:"id"`
	Entry   string `json:"entry"`
	Outcome string `json:"outcome"`
}

type coverageManifest struct {
	Features []coverageFeature `json:"features"`
}

//go:embed coverage_routes.json
var defaultCoverageRoutes string

func loadCoverageManifest(r io.Reader) (coverageManifest, error) {
	var m coverageManifest
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("decode coverage manifest: %w", err)
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return m, fmt.Errorf("coverage manifest must contain exactly one JSON object")
	}
	return m, m.validate()
}

func (m coverageManifest) validate() error {
	if len(m.Features) == 0 {
		return fmt.Errorf("coverage manifest has no features")
	}
	features := make(map[string]bool)
	for _, feature := range m.Features {
		if !scenarioIDPattern.MatchString(feature.ID) || features[feature.ID] {
			return fmt.Errorf("invalid or duplicate coverage feature %q", feature.ID)
		}
		features[feature.ID] = true
		if len(feature.Routes) == 0 {
			return fmt.Errorf("coverage feature %q has no routes", feature.ID)
		}
		routes := make(map[string]bool)
		for _, route := range feature.Routes {
			if !scenarioIDPattern.MatchString(route.ID) || routes[route.ID] {
				return fmt.Errorf("invalid or duplicate coverage route %q", feature.ID+"/"+route.ID)
			}
			routes[route.ID] = true
			if strings.TrimSpace(route.Entry) == "" || strings.TrimSpace(route.Outcome) == "" {
				return fmt.Errorf("coverage route %q requires an entry and an outcome", feature.ID+"/"+route.ID)
			}
			if strings.ContainsFunc(route.Entry, unicode.IsControl) {
				return fmt.Errorf("coverage route %q has an invalid entry point; describe the user action on one line", feature.ID+"/"+route.ID)
			}
		}
	}
	return nil
}

// scenariosByRoute joins the catalog to the executable registry. Only explicit
// route references count; sharing an outcome or recipe does not imply coverage.
func (m coverageManifest) scenariosByRoute(reg *Registry) (map[string][]Scenario, error) {
	byRoute := make(map[string][]Scenario)
	for _, feature := range m.Features {
		for _, route := range feature.Routes {
			byRoute[feature.ID+"/"+route.ID] = nil
		}
	}
	for _, sc := range reg.List() {
		if len(sc.Routes) == 0 {
			return nil, fmt.Errorf("scenario %q has no coverage routes; set Routes to the exact feature/entry IDs it proves", sc.ID)
		}
		seen := make(map[string]bool)
		for _, id := range sc.Routes {
			if _, ok := byRoute[id]; !ok {
				return nil, fmt.Errorf("scenario %q references unknown coverage route %q; fix Routes or catalog the entry in coverage_routes.json", sc.ID, id)
			}
			if seen[id] {
				return nil, fmt.Errorf("scenario %q repeats coverage route %q; remove the duplicate from Routes", sc.ID, id)
			}
			seen[id] = true
			byRoute[id] = append(byRoute[id], sc)
		}
	}
	return byRoute, nil
}

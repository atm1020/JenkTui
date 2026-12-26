package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// SeedProfile identifies which disposable Jenkins fixture profile a scenario requires.
type SeedProfile string

const (
	SeedProfileSmoke SeedProfile = "smoke"
)

const DefaultSuiteName = "smoke"

var (
	ErrUnknownScenario      = errors.New("unknown scenario")
	ErrUnknownSuite         = errors.New("unknown suite")
	ErrEmptySelection       = errors.New("empty scenario selection")
	ErrDuplicateScenario    = errors.New("duplicate scenario selection")
	ErrSuiteMismatch        = errors.New("scenario does not belong to selected suite")
	ErrIncompatibleProfiles = errors.New("selected scenarios require incompatible seed profiles")
	ErrInvalidScenario      = errors.New("invalid scenario definition")
)

var scenarioIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

// Scenario defines one isolated end-to-end check that runs sequentially inside a suite.
// To add a new scenario in a follow-up ticket, register it in registerDefaultScenarios
// with a stable ID, suite name, seed profile, description, and Run function.
type Scenario struct {
	ID          string
	RecipeID    string   // Optional primary recipe label for failure bundles.
	Routes      []string // Exact feature/entry IDs proved by this scenario.
	Suite       string
	SeedProfile SeedProfile
	Description string
	Exception   *ScenarioException
	Run         func(ctx context.Context, sc *ScenarioContext) error
}

// Selection chooses scenarios by suite and/or ordered stable scenario IDs.
// SuiteSet marks that a suite flag was explicitly provided (so -suite "" is
// rejected as an empty selection rather than falling back to the default suite).
type Selection struct {
	Suite       string
	SuiteSet    bool
	ScenarioIDs []string
}

// Registry stores registered E2E scenarios in deterministic registration order.
type Registry struct {
	order []Scenario
	byID  map[string]Scenario
}

// NewRegistry creates an empty scenario registry.
func NewRegistry() *Registry {
	return &Registry{
		byID: make(map[string]Scenario),
	}
}

// Register validates and adds a scenario to the registry.
func (r *Registry) Register(s Scenario) error {
	if !scenarioIDPattern.MatchString(s.ID) {
		return fmt.Errorf("%w: scenario ID %q must match %s", ErrInvalidScenario, s.ID, scenarioIDPattern.String())
	}
	if strings.TrimSpace(s.Suite) == "" {
		return fmt.Errorf("%w: scenario %q must declare a suite", ErrInvalidScenario, s.ID)
	}
	if s.SeedProfile == "" {
		return fmt.Errorf("%w: scenario %q must declare a seed profile", ErrInvalidScenario, s.ID)
	}
	if s.Run == nil {
		return fmt.Errorf("%w: scenario %q must provide a Run function", ErrInvalidScenario, s.ID)
	}
	if _, exists := r.byID[s.ID]; exists {
		return fmt.Errorf("%w: scenario %q is already registered", ErrInvalidScenario, s.ID)
	}
	r.byID[s.ID] = s
	r.order = append(r.order, s)
	return nil
}

// MustRegister registers a scenario and panics if its definition is invalid.
func (r *Registry) MustRegister(s Scenario) {
	if err := r.Register(s); err != nil {
		panic(err)
	}
}

// List returns all registered scenarios in registration order.
func (r *Registry) List() []Scenario {
	return slices.Clone(r.order)
}

// Suites returns all registered suite names sorted alphabetically.
func (r *Registry) Suites() []string {
	seen := make(map[string]bool)
	var suites []string
	for _, s := range r.order {
		if !seen[s.Suite] {
			seen[s.Suite] = true
			suites = append(suites, s.Suite)
		}
	}
	slices.Sort(suites)
	return suites
}

// Select resolves scenarios matching sel, preserving requested order for explicit IDs.
// It rejects unknown IDs, unknown suites, duplicates, suite mismatches, empty selections
// (including blank or empty items in explicit -scenario or -suite arguments), and mixed
// seed profiles in a single suite invocation.
func (r *Registry) Select(sel Selection) ([]Scenario, error) {
	suite := strings.TrimSpace(sel.Suite)
	if (sel.SuiteSet || sel.Suite != "") && suite == "" {
		return nil, fmt.Errorf("%w: suite name must not be blank", ErrEmptySelection)
	}

	var ids []string
	if len(sel.ScenarioIDs) > 0 {
		for _, raw := range sel.ScenarioIDs {
			for part := range strings.SplitSeq(raw, ",") {
				id := strings.TrimSpace(part)
				if id == "" {
					return nil, fmt.Errorf("%w: scenario selection %q contains an empty scenario ID", ErrEmptySelection, raw)
				}
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("%w: scenario list is empty", ErrEmptySelection)
		}
	}

	var chosen []Scenario
	if len(ids) > 0 {
		if suite != "" && !r.hasSuite(suite) {
			return nil, fmt.Errorf("%w: %q (available suites: %s)", ErrUnknownSuite, suite, formatList(r.Suites()))
		}
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			if seen[id] {
				return nil, fmt.Errorf("%w: scenario %q specified more than once", ErrDuplicateScenario, id)
			}
			sc, ok := r.byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: %q (available scenarios: %s)", ErrUnknownScenario, id, formatList(r.scenarioIDs()))
			}
			if suite != "" && sc.Suite != suite {
				return nil, fmt.Errorf("%w: scenario %q belongs to suite %q, not %q", ErrSuiteMismatch, sc.ID, sc.Suite, suite)
			}
			seen[id] = true
			chosen = append(chosen, sc)
		}
	} else {
		if suite == "" {
			suite = DefaultSuiteName
		}
		if !r.hasSuite(suite) {
			if len(r.order) == 0 {
				return nil, fmt.Errorf("%w: no scenarios registered", ErrEmptySelection)
			}
			return nil, fmt.Errorf("%w: %q (available suites: %s)", ErrUnknownSuite, suite, formatList(r.Suites()))
		}
		for _, sc := range r.order {
			if sc.Suite == suite {
				chosen = append(chosen, sc)
			}
		}
	}

	if len(chosen) == 0 {
		return nil, fmt.Errorf("%w: selection matched 0 scenarios", ErrEmptySelection)
	}

	profile := chosen[0].SeedProfile
	for _, sc := range chosen[1:] {
		if sc.SeedProfile != profile {
			return nil, fmt.Errorf("%w: %q requires %q while %q requires %q",
				ErrIncompatibleProfiles, chosen[0].ID, profile, sc.ID, sc.SeedProfile)
		}
	}
	return chosen, nil
}

func (r *Registry) hasSuite(suite string) bool {
	for _, s := range r.order {
		if s.Suite == suite {
			return true
		}
	}
	return false
}

func (r *Registry) scenarioIDs() []string {
	ids := make([]string, len(r.order))
	for i, s := range r.order {
		ids[i] = s.ID
	}
	return ids
}

func formatList(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

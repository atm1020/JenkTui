package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const shardPlanSchemaVersion = 1

// fallbackWeightMS stands in for a scenario with no observed duration, such as a
// newly registered one. It is close to the mean of the observed durations.
const fallbackWeightMS = 15_000

// observedWeightsMS holds scenario durations from the passing full suite in
// GitHub Actions run 53141494168 (commit 202b5d349bbf, artifact
// terminal-e2e-regression-summary-full, fixture image hash 7c80933e6cc336dc,
// pre-seeded start). Extracted from its summary.json with:
//
//	jq -r '.scenarios[] | select(.duration_ms > 0) | "\(.id) \(.duration_ms)"' summary.json
//
// They only steer balance. A missing or old entry never drops a scenario.
var observedWeightsMS = map[string]int64{
	"home-authenticated":             5503,
	"home-restart-state":             5809,
	"favorites-lifecycle":            10871,
	"search-job-build-log":           8256,
	"trigger-my-runs":                36209,
	"search-shortcuts-palette-scope": 11307,
	"folder-nested-navigation":       7930,
	"favorites-folder-and-job":       18715,
	"replay-build-navigation":        5732,
	"home-layout-120x35":             4665,
	"home-layout-80x24":              4665,
	"home-layout-48x20":              4535,
	"home-layout-20x20":              4516,
	"terminal-min-size-boundaries":   5469,
	"theme-selector-controls":        7762,
	"help-palette-controls":          16997,
	"job-build-master-detail":        9722,
	"parallel-build-logs":            8656,
	"job-states-recovery":            8645,
	"log-scope-focus-controls":       31527,
	"log-heavy-nav-search-wrap":      8384,
	"log-timestamps-and-visual":      8950,
	"log-timestamp-custom-config":    6220,
	"log-live-follow-and-my-runs":    32614,
	"param-builds-ordinary":          22121,
	"param-builds-dynamic":           15073,
	"build-actions-cancel":           24123,
	"build-actions-artifacts":        8336,
	"server-identity-lifecycle":      15723,
	"my-runs-actors-second-process":  49018,
	"store-upgrade-v1":               7410,
	"store-refuse-beta-v2":           5192,
	"completion-footer-retry":        48095,
	"error-details-dialogs":          7207,
	"crumb-preflight-flows":          59127,
}

// ShardPlan is the machine-readable assignment of the full suite to shards.
type ShardPlan struct {
	SchemaVersion int     `json:"schema_version"`
	ShardCount    int     `json:"shard_count"`
	Shards        []Shard `json:"shards"`
}

// Shard is one invocation's share of the full suite, in registration order.
type Shard struct {
	Index       int      `json:"index"`
	EstimatedMS int64    `json:"estimated_ms"`
	ScenarioIDs []string `json:"scenario_ids"`
}

// planShards splits the full suite into count shards. Scenarios are placed
// longest first on the shard with the least estimated time, then the fewest
// scenarios, then the lowest index. Equal weights keep registration order.
func planShards(reg *Registry, count int, weights map[string]int64) (ShardPlan, error) {
	scenarios, err := reg.Select(Selection{Suite: FullSuiteName})
	if err != nil {
		return ShardPlan{}, err
	}
	if count < 1 || count > len(scenarios) {
		return ShardPlan{}, fmt.Errorf("shard count %d must be between 1 and %d", count, len(scenarios))
	}

	weight := make([]int64, len(scenarios))
	order := make([]int, len(scenarios))
	for i, sc := range scenarios {
		order[i] = i
		switch {
		case sc.skips():
		case weights[sc.ID] > 0:
			weight[i] = weights[sc.ID]
		default:
			weight[i] = fallbackWeightMS
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(weight[b], weight[a]) })

	plan := ShardPlan{SchemaVersion: shardPlanSchemaVersion, ShardCount: count, Shards: make([]Shard, count)}
	members := make([][]int, count)
	for _, i := range order {
		best := 0
		for s := 1; s < count; s++ {
			if cmp.Or(
				cmp.Compare(plan.Shards[s].EstimatedMS, plan.Shards[best].EstimatedMS),
				cmp.Compare(len(members[s]), len(members[best])),
			) < 0 {
				best = s
			}
		}
		members[best] = append(members[best], i)
		plan.Shards[best].EstimatedMS += weight[i]
	}
	for s := range plan.Shards {
		slices.Sort(members[s])
		plan.Shards[s].Index = s + 1
		for _, i := range members[s] {
			plan.Shards[s].ScenarioIDs = append(plan.Shards[s].ScenarioIDs, scenarios[i].ID)
		}
	}
	return plan, nil
}

// shardScenarioIDs resolves an "index/count" argument, with a 1-based index.
func shardScenarioIDs(reg *Registry, arg string) ([]string, error) {
	indexText, countText, _ := strings.Cut(arg, "/")
	index, indexErr := strconv.Atoi(indexText)
	count, countErr := strconv.Atoi(countText)
	if indexErr != nil || countErr != nil || index < 1 || index > count {
		return nil, fmt.Errorf("invalid shard %q: want index/count with 1 <= index <= count, such as 1/4", arg)
	}
	plan, err := planShards(reg, count, observedWeightsMS)
	if err != nil {
		return nil, err
	}
	return plan.Shards[index-1].ScenarioIDs, nil
}
